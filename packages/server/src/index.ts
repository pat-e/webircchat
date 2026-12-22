import { AlertManager } from "./alerts";
import Fastify from "fastify";
import websocket from "@fastify/websocket";
import staticFiles from "@fastify/static";
import { existsSync } from "node:fs";
import { resolve } from "node:path";
import { timingSafeEqual, createHash } from "node:crypto";
import { z } from "zod";
import type { Push, State } from "@webircchat/shared";
import { config, atom, line } from "./config";
import { DB, redactSettings } from "./db";
import { loadSession } from "./session";
import { loadRequestRules, seedRequestRules } from "./requestRules";
import { seedPresets } from "./presets";
import { seedExtractPasswords } from "./xdcc/extractor";
import { UiPrefsStore } from "./uiPrefs";
import { IrcManager } from "./irc/IrcManager";
import { XdccQueueManager } from "./xdcc/XdccQueueManager";
import { DccManager } from "./xdcc/DccManager";
import { api, redact } from "./routes/api";
export async function buildServer(
  opts = config,
  root = resolve(__dirname, "../../client/dist"),
) {
  const app = Fastify();
  const base = opts.basePath;
  const db = new DB(opts.configDir);
  await seedPresets(opts.configDir);
  await seedRequestRules(opts.configDir);
  seedExtractPasswords(opts.configDir);
  await app.register(websocket);
  const push: Push = (type, data) => {
    if (!app.websocketServer.clients.size) return;
    const json = JSON.stringify({ type, data });
    for (const ws of app.websocketServer.clients)
      if (ws.readyState === 1) ws.send(json);
  };
  const networks = db.networks();
  const session = await loadSession(opts.configDir, networks);
  const uiPrefs = new UiPrefsStore(opts.configDir);
  const alerts = new AlertManager(db, push);
  const irc = new IrcManager(db, push, opts.configDir, session ?? new Map(), alerts, uiPrefs);
  const q = (irc.queue = new XdccQueueManager(
    db,
    irc,
    push,
    new DccManager(opts),
    opts.configDir,
    undefined,
    alerts,
  ));
  const state = (): State => ({
    requestRules: loadRequestRules(opts.configDir).rules,
    networks: db.networks().map(redact),
    states: db.networks().map((n) => irc.state(n.id)),
    alerts: alerts.list(),
    transfers: q.items,
    settings: redactSettings(db.settings),
    offers: [...q.offers.values()],
    uiPrefs: uiPrefs.get(),
    uiPrefsInitialized: uiPrefs.isInitialized(),
  });
  app.addHook("onClose", async () => {
    q.close();
    irc.close();
    alerts.close();
    db.sql.close();
  });
  app.setErrorHandler((e: Error, req, reply) =>
    reply.code(400).send({ error: e.message }),
  );
  for (const path of new Set(["/healthz", base + "/healthz"]))
    app.get(path, async () => ({ ok: true }));
  const digest = (s: string) => createHash("sha256").update(s).digest();
  app.addHook("onRequest", async (req, reply) => {
    const path = req.url.split("?")[0];
    if (!opts.password || path === "/healthz" || path === base + "/healthz")
      return;
    // The client bundle holds no secrets and must load so its login form can
    // appear. Everything under /api and the WebSocket stay protected.
    const protectedPath =
      path === base + "/ws" ||
      path === base + "/api" ||
      path.startsWith(base + "/api/");
    if (!protectedPath && (req.method === "GET" || req.method === "HEAD"))
      return;
    const auth = req.headers.authorization || "";
    const reqUser = opts.username || "";
    const expected = reqUser ? `${reqUser}:${opts.password}` : opts.password;
    let value = auth.startsWith("Bearer ") ? auth.slice(7) : "";
    if (auth.startsWith("Basic ")) {
      const pair = Buffer.from(auth.slice(6), "base64").toString();
      if (reqUser) value = pair;
      else if (pair.includes(":")) value = pair.slice(pair.indexOf(":") + 1);
    }
    if (path === base + "/ws" && !value)
      value = new URLSearchParams(req.url.split("?")[1]).get("token") || "";
    if (!timingSafeEqual(digest(value), digest(expected)))
      return reply
        .header("WWW-Authenticate", 'Basic realm="WebIRC"')
        .code(401)
        .send({ error: "Unauthorized", usernameRequired: Boolean(reqUser) });
  });
  app.register(async (a) => api(a, db, irc, q, alerts, uiPrefs, push, state, base, opts), {
    prefix: base + "/api",
  });
  app.get(base + "/ws", { websocket: true }, (ws) => {
    ws.send(JSON.stringify({ type: "init_state", data: state() }));
    ws.on("message", (raw) => {
      try {
        const p = z
          .object({
            type: z.enum(["send", "mark_read"]),
            networkId: atom,
            target: atom,
            text: line.optional(),
          })
          .parse(JSON.parse(raw.toString()));
        if (p.type === "send")
          irc.send(p.networkId, p.target, line.parse(p.text));
        else irc.read(p.networkId, p.target);
      } catch (e) {
        ws.send(JSON.stringify({ type: "error", data: String(e) }));
      }
    });
  });
  if (base) app.get(base, async (_, reply) => reply.redirect(base + "/"));
  if (existsSync(root)) {
    await app.register(staticFiles, { root, prefix: base + "/" });
    app.setNotFoundHandler((req, reply) => {
      const path = req.url.split("?")[0];
      if (
        req.method === "GET" &&
        path.startsWith(base + "/") &&
        !path.startsWith(base + "/api/") &&
        !path.includes(".")
      )
        return reply.sendFile("index.html");
      return reply.code(404).send({ error: "Not found" });
    });
  }
  for (const n of networks)
    if (
      session?.get(n.id)?.connected ??
      (n.autoConnect ||
        q.items.some((t) => t.networkId === n.id && t.status === "queued"))
    )
      irc.connect(n.id);
  return app;
}
if (require.main === module)
  buildServer()
    .then(async (app) => {
      for (const sig of ["SIGINT", "SIGTERM"])
        process.once(sig, () => void app.close());
      console.log(await app.listen({ port: config.port, host: config.host }));
    })
    .catch((e) => {
      console.error(e);
      process.exit(1);
    });
