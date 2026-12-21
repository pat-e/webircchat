import type { AlertManager } from "../alerts";
import type { FastifyInstance } from "fastify";
import { createReadStream, existsSync, statSync } from "node:fs";
import { basename } from "node:path";
import { z } from "zod";
import {
  parseSmartPaste,
  type Network,
  type NickServRequest,
  type Push,
  type State,
} from "@webircchat/shared";
import { atom, config, line } from "../config";
import { redactSettings, type DB } from "../db";
import { loadPresets } from "../presets";
import { readExtractPasswordsFile, saveExtractPasswordsFile } from "../xdcc/extractor";
import type { UiPrefsStore } from "../uiPrefs";
import type { IrcManager } from "../irc/IrcManager";
import type { XdccQueueManager } from "../xdcc/XdccQueueManager";
import { XdccSearchService } from "../xdcc/XdccSearchService";
export function redact({
  password,
  saslPassword,
  performCommands,
  ...safe
}: Network) {
  return safe;
}
export function api(
  app: FastifyInstance,
  db: DB,
  irc: IrcManager,
  q: XdccQueueManager,
  alerts: AlertManager,
  uiPrefs: UiPrefsStore,
  push: Push,
  state: () => State,
  basePath: string,
  paths: {
    downloadDir?: string;
    incompleteDir?: string;
    configDir?: string;
    history?: number;
    username?: string;
    password?: string;
    externalAuth?: string;
  } = {},
) {
  const search = new XdccSearchService(db, irc);
  const id = (r: { params: unknown }) =>
    z.object({ id: z.string() }).parse(r.params).id;
  const paste = z.object({
    text: z.string(),
    networkId: z.string().optional(),
    channel: atom.optional(),
    bot: atom.optional(),
  });
  app.get("/config", async (r) => {
    const headerAuth =
      typeof r.headers["x-authentik-username"] === "string" && r.headers["x-authentik-username"]
        ? "Authentik"
        : typeof r.headers["cf-access-authenticated-user-email"] === "string" && r.headers["cf-access-authenticated-user-email"]
          ? "Cloudflare Access"
          : typeof r.headers["remote-user"] === "string" && r.headers["remote-user"]
            ? "Reverse proxy"
            : "";
    return {
      basePath,
      downloadDir: paths.downloadDir ?? "",
      incompleteDir: paths.incompleteDir ?? "",
      configDir: paths.configDir ?? "",
      historyLimit: paths.history ?? 0,
      authEnabled: Boolean(paths.password),
      authUsernameEnabled: Boolean(paths.password && paths.username),
      externalAuth: paths.externalAuth || headerAuth,
    };
  });
  app.get("/presets", async () =>
    loadPresets(paths.configDir ?? config.configDir),
  );
  app.get("/alerts", async () => alerts.list());
  app.post("/alerts/:id/ack", async (r) => {
    alerts.ack(id(r));
    return { ok: true };
  });
  app.post("/alerts/ack-all", async () => {
    alerts.ackAll();
    return { ok: true };
  });
  app.post("/alerts/purge", async (r) => {
    alerts.purge(
      z
        .object({
          olderThanDays: z.number().int().positive().nullable().optional(),
          includeActive: z.boolean().optional(),
        })
        .parse(r.body),
    );
    return { ok: true };
  });
  app.get("/alerts/export", async (_, reply) =>
    reply
      .type("text/plain; charset=utf-8")
      .header("Content-Disposition", 'attachment; filename="webircchat-alerts.txt"')
      .send(alerts.exportText()),
  );
  app.get("/state", async () => state());
  app.get("/networks", async () => db.networks().map(redact));
  app.get("/networks/:id", async (r) => redact(db.network(id(r))));
  app.post("/networks", async (r) => {
    const n = db.saveNetwork(r.body);
    if (n.autoConnect) irc.connect(n.id);
    push("init_state", state());
    return redact(n);
  });
  app.route({
    method: ["PUT", "PATCH"],
    url: "/networks/:id",
    handler: async (r) => {
      const n = db.saveNetwork(r.body, id(r));
      push("init_state", state());
      return redact(n);
    },
  });
  app.delete("/networks/:id", async (r) => {
    const key = id(r);
    irc.disconnect(key);
    alerts.resolveMatching(a => a.networkId === key, "Network removed");
    for (const t of q.items) if (t.networkId === key) q.remove(t.id);
    for (const o of q.offers.values()) if (o.networkId === key) q.reject(o.id);
    db.sql.prepare("DELETE FROM networks WHERE id=?").run(key);
    irc.states.delete(key);
    push("init_state", state());
    return { ok: true };
  });
  for (const action of ["connect", "disconnect"] as const)
    app.post("/networks/:id/" + action, async (r) => {
      irc[action](id(r));
      return irc.state(id(r));
    });
  app.get("/networks/:id/buffers", async (r) => irc.state(id(r)).buffers);
  app.get("/networks/:id/channels", async (r) =>
    irc.state(id(r)).buffers.filter((b) => b.joined),
  );
  app.get("/networks/:id/messages", async (r) => {
    const p = z
      .object({
        target: atom,
        before: z.coerce.number().int().optional(),
        limit: z.coerce.number().int().min(1).max(500).optional(),
      })
      .parse(r.query);
    return irc.applyDebugOverlay(db.history(id(r), p.target, p.before, p.limit));
  });
  app.post("/networks/:id/send", async (r) => {
    const p = z.object({ target: atom, text: line }).parse(r.body);
    irc.send(id(r), p.target, p.text);
    return { ok: true };
  });
  app.post("/networks/:id/nickserv", async (r) => {
    const key = id(r);
    const p: NickServRequest = z.object({
      action: z.enum(["register", "identify", "verify"]),
      password: line.optional(),
      useDefaultPassword: z.boolean().optional(),
      email: line.optional(),
      code: line.optional(),
      rawCommand: line.optional(),
      savePerform: z.boolean().optional(),
      saveAsDefault: z.boolean().optional(),
    }).parse(r.body);
    const email = p.email?.trim();
    const explicitPassword = p.password?.trim();
    const password = explicitPassword || (p.useDefaultPassword ? db.settings.defaultNickServPassword : "");
    irc.nickServ(key, p, password);
    if (p.action !== "verify" && p.savePerform !== false) {
      const performCommands = db.network(key).performCommands.filter(
        (cmd) => !/^\/?msg\s+nickserv\s+identify\b/i.test(cmd.trimStart()),
      );
      performCommands.push(`/msg NickServ IDENTIFY ${password}`);
      db.saveNetwork({ performCommands }, key);
    }
    if (p.saveAsDefault && (email || explicitPassword)) {
      const settings = db.updateSettings({
        ...(email && { defaultNickServEmail: email }),
        ...(explicitPassword && { defaultNickServPassword: explicitPassword }),
      });
      push("settings_update", redactSettings(settings));
    }
    return { ok: true };
  });
  app.post("/networks/:id/read", async (r) => {
    irc.read(id(r), z.object({ target: atom }).parse(r.body).target);
    return { ok: true };
  });
  app.get("/xdcc/transfers", async () => q.items);
  app.get("/xdcc/transfers/:id", async (r) => q.get(id(r)));
  app.post("/xdcc/transfers", async (r) => {
    const p = z
      .object({
        networkId: atom,
        channel: atom.or(z.literal("")).default(""),
        bot: atom,
        packNumber: z.number().int().positive(),
      })
      .parse(r.body);
    irc.connect(p.networkId);
    if (p.channel && irc.ready(p.networkId, ""))
      irc.join(p.networkId, p.channel);
    return q.enqueue(p.networkId, p.channel, p.bot, p.packNumber);
  });
  app.delete("/xdcc/transfers/:id", async (r) => {
    q.remove(id(r));
    return { ok: true };
  });
  app.post("/xdcc/transfers/:id/pause", async (r) => q.pause(id(r)));
  app.post("/xdcc/transfers/:id/resume", async (r) => q.resume(id(r)));
  app.post("/xdcc/transfers/resume-all", async () => {
    q.resumeAll();
    return { ok: true };
  });
  app.patch("/xdcc/transfers/:id", async (r) => {
    const { autoResume } = z.object({ autoResume: z.boolean() }).parse(r.body);
    return q.setAutoResume(id(r), autoResume);
  });
  app.post("/xdcc/transfers/auto-resume", async (r) => {
    const { enabled } = z.object({ enabled: z.boolean() }).parse(r.body);
    q.setAutoResumeAll(enabled);
    return { ok: true };
  });
  app.post("/xdcc/transfers/:id/cancel", async (r) => {
    q.cancel(id(r));
    return q.get(id(r));
  });
  app.post("/xdcc/transfers/:id/retry", async (r) => q.retry(id(r)));
  app.post("/xdcc/transfers/clear", async () => {
    q.clear();
    return { ok: true };
  });
  app.get("/xdcc/offers", async () => [...q.offers.values()]);
  app.post("/xdcc/offers/:id/accept", async (r) => q.accept(id(r)));
  app.post("/xdcc/offers/:id/reject", async (r) => {
    q.reject(id(r));
    return { ok: true };
  });
  app.post("/xdcc/parse", async (r) => {
    const p = paste.parse(r.body);
    return parseSmartPaste(p.text, p.bot);
  });
  app.post("/xdcc/import", async (r) => {
    const p = paste.parse(r.body);
    const items = q.importSmartPaste(p.text, p.networkId, p.channel, p.bot);
    push("init_state", state());
    return items;
  });
  app.get("/xdcc/search", async (r) => {
    const p = z
      .object({
        q: z.string().trim().default(""),
      })
      .parse(r.query);
    return search.search(p.q);
  });
  app.get("/settings", async () => redactSettings(db.settings));
  app.route({
    method: ["PUT", "PATCH"],
    url: "/settings",
    handler: async (r) => {
      const s = redactSettings(db.updateSettings(r.body));
      if (!s.debugShowPasswords) irc.scrubDebugOverlay();
      push("settings_update", s);
      q.tick();
      return s;
    },
  });
  app.get("/ui-prefs", async () => uiPrefs.get());
  app.route({
    method: ["PUT", "PATCH"],
    url: "/ui-prefs",
    handler: async (r) => {
      const next = uiPrefs.update(r.body);
      push("ui_prefs_update", next);
      return next;
    },
  });
  app.get("/extract-passwords", async () =>
    readExtractPasswordsFile(paths.configDir ?? config.configDir),
  );
  app.route({
    method: ["PUT", "PATCH"],
    url: "/extract-passwords",
    handler: async (r) => {
      const body = z.object({ content: z.string().max(1_000_000) }).parse(r.body);
      return saveExtractPasswordsFile(paths.configDir ?? config.configDir, body.content);
    },
  });
  app.post("/reset", async () => {
    q.reset();
    irc.reset();
    alerts.purge({ includeActive: true });
    db.reset();
    uiPrefs.reset();
    push("init_state", state());
    return { ok: true };
  });
  app.get("/downloads/:id/file", async (r, reply) => {
    const t = q.get(id(r));
    if (t.status !== "completed" || !t.localPath || !existsSync(t.localPath))
      return reply.code(404).send({ error: "Unavailable" });
    if (statSync(t.localPath).isDirectory())
      return reply
        .code(400)
        .send({ error: "Extracted into a folder on disk — browse your downloads directory on the server." });
    return reply
      .header(
        "Content-Disposition",
        "attachment; filename*=UTF-8''" +
          encodeURIComponent(basename(t.localPath)),
      )
      .type("application/octet-stream")
      .send(createReadStream(t.localPath));
  });
}
