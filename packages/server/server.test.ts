import type { Message, ServerEvent } from "@webircchat/shared";
import { it, expect, afterEach, vi } from "vitest";
import { once } from "node:events";
import { parse } from "yaml";
import { loadSession } from "./src/session";
import net from "node:net";
import fs from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { config, settingsSchema } from "./src/config";
import {
  DccManager,
  finishFile,
  sanitizeFilename,
  parseDcc,
} from "./src/xdcc/DccManager";
import { DB } from "./src/db";
import { XdccQueueManager } from "./src/xdcc/XdccQueueManager";
import { buildServer } from "./src/index";
import { loadPresets, seedPresets } from "./src/presets";
const cleanup: (() => unknown)[] = [];
afterEach(async () => {
  while (cleanup.length) await cleanup.pop()!();
});
async function temp() {
  const configDir = await fs.mkdtemp(path.join(os.tmpdir(), "irc-"));
  cleanup.push(() => fs.rm(configDir, { force: true, recursive: true }));
  const incompleteDir = path.join(configDir, "partial");
  await fs.mkdir(incompleteDir);
  return {
    ...config,
    configDir,
    incompleteDir,
    downloadDir: path.join(configDir, "done"),
  };
}
async function listen() {
  const server = net.createServer();
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  cleanup.push(() => server.close());
  return { server, port: (server.address() as net.AddressInfo).port };
}
it("sanitizes paths and preserves existing downloads", async () => {
  expect(sanitizeFilename("../test\\a\0b.txt")).toBe("ab.txt");
  expect(() => sanitizeFilename("../..")).toThrow();
  const { configDir: d } = await temp();
  await fs.writeFile(d + "/file.txt", "old");
  await fs.writeFile(d + "/partial/file.txt", "new");
  expect(await finishFile(d + "/partial/file.txt", d, "file.txt")).toBe(
    d + "/file (1).txt",
  );
  expect(await fs.readFile(d + "/file.txt", "utf8")).toBe("old");
});
it.each([0, 5, 2 ** 32])(
  "active DCC with offset %i and cumulative ACK",
  async (offset) => {
    const opts = await temp(),
      dcc = new DccManager(opts);
    const { server, port } = await listen();
    const partial = opts.incompleteDir + "/a file";
    if (offset) {
      await fs.writeFile(partial, "hello");
      await fs.truncate(partial, offset);
    }
    const o = parseDcc(
      "id",
      "bot",
      'DCC SEND "a file" 2130706433 ' + port + " " + (offset + 3),
    );
    const conn = once(server, "connection");
    const sent = vi.fn((line: string) =>
      dcc.accept(parseDcc("id", "bot", line.replace("RESUME", "ACCEPT"))),
    );
    const result = dcc.receive(
      o,
      settingsSchema.parse({}),
      sent,
      () => {},
      AbortSignal.timeout(3000),
    );
    const [socket] = await conn;
    const ack = once(socket, "data");
    socket.write("abc");
    const [buf] = await ack;
    expect(buf.length).toBe(offset > 0xffffffff ? 8 : 4);
    expect(
      buf.length === 8 ? Number(buf.readBigUInt64BE()) : buf.readUInt32BE(),
    ).toBe(offset + 3);
    const done = await result;
    expect((await fs.stat(done.localPath)).size).toBe(offset + 3);
    if (offset)
      expect(sent).toHaveBeenCalledWith(
        'DCC RESUME "a file" ' + port + " " + offset,
      );
    if (offset === 5)
      expect(await fs.readFile(done.localPath, "utf8")).toBe("helloabc");
  },
);
it("accepts a reverse DCC connection and echoes its token", async () => {
  const opts = await temp(),
    dcc = new DccManager(opts);
  const { server, port } = await listen();
  server.close();
  const s = settingsSchema.parse({
    passiveDccEnabled: true,
    publicIp: "127.0.0.1",
    passivePortMin: port,
    passivePortMax: port,
  });
  let ack: Promise<any[]>;
  const done = await dcc.receive(
    parseDcc("id", "bot", "SEND test 0 0 4 777"),
    s,
    (line) => {
      expect(line).toBe("DCC SEND test 2130706433 " + port + " 4 777");
      const socket = net.connect(port, "127.0.0.1");
      ack = once(socket, "data");
      socket.write("data");
    },
    () => {},
    AbortSignal.timeout(3000),
  );
  expect((await ack!)[0].readUInt32BE()).toBe(4);
  expect(await fs.readFile(done.localPath, "utf8")).toBe("data");
});
it("limits global and per-bot concurrency and restores requests", async () => {
  const db = new DB((await temp()).configDir);
  cleanup.push(() => db.sql.close());
  const { id } = db.saveNetwork({ host: "localhost" });
  const irc = {
    ready: () => true,
    say: vi.fn(),
    connect: vi.fn(),
    join: vi.fn(),
    ctcp: vi.fn(),
  };
  const q = new XdccQueueManager(db, irc, () => {});
  cleanup.push(() => q.close());
  const list = ["A", "a", "B", "C"].map((b, i) => q.enqueue(id, "", b, i + 1));
  expect(list.map((t) => t.status)).toEqual([
    "requesting",
    "queued",
    "requesting",
    "queued",
  ]);
  q.notice(id, "A", "Added you to the main queue position 3");
  expect(list[0].queuePosition).toBe(3);
  q.cancel(list[0].id);
  q.tick();
  expect(list[1].status).toBe("requesting");
  q.handleDcc(id, "other", "DCC SEND x 2130706433 9999 7");
  expect(q.offers.size).toBe(1);
  q.close();
  const restored = new XdccQueueManager(db, irc, () => {});
  cleanup.push(() => restored.close());
  expect(restored.items.map((t) => t.status)).toEqual([
    "cancelled",
    "queued",
    "queued",
    "queued",
  ]);
});
it("serves authenticated REST, SPA, WS and public health under a subpath", async () => {
  const opts = await temp();
  await fs.writeFile(opts.configDir + "/index.html", "app");
  const app = await buildServer(
    { ...opts, basePath: "/irc", password: "secret" },
    opts.configDir,
  );
  cleanup.push(() => app.close());
  const headers = { authorization: "Bearer secret" };
  for (const url of ["/healthz", "/irc/healthz"])
    expect((await app.inject(url)).statusCode).toBe(200);
  expect((await app.inject("/irc/api/state")).statusCode).toBe(401);
  expect((await app.inject("/irc/api/config")).statusCode).toBe(401);
  // the static client shell loads without credentials so the login form can show
  expect((await app.inject("/irc/")).body).toBe("app");
  expect((await app.inject({ url: "/irc/route", headers })).body).toBe("app");
  expect((await app.inject({ url: "/irc/", headers })).body).toBe("app");
  const res = await app.inject({
    method: "POST",
    url: "/irc/api/networks",
    headers,
    payload: { host: "irc.test", password: "hidden" },
  });
  expect(res.statusCode).toBe(200);
  expect(res.json().password).toBeUndefined();
  const ws = await app.injectWS("/irc/ws?token=secret");
  const msg = once(ws, "message");
  ws.send(
    JSON.stringify({
      type: "mark_read",
      networkId: res.json().id,
      target: "#test",
    }),
  );
  expect(JSON.parse((await msg)[0].toString()).type).toBe("channel_update");
  ws.close();
});
it("keeps the NickServ password private across settings, state and WebSocket updates", async () => {
  const opts = await temp();
  const app = await buildServer({ ...opts, basePath: "", password: "" });
  cleanup.push(() => app.close());
  const secret = "private-default-password";
  const update = (payload: object, method: "PUT" | "PATCH" = "PATCH") =>
    app.inject({ method, url: "/api/settings", payload });
  const saved = await update({ defaultNickServPassword: secret });
  const frames: ServerEvent[] = [];
  const ws = await app.injectWS("/ws", {}, {
    onInit: (socket) => socket.on("message", (m) => frames.push(JSON.parse(m.toString()))),
  });
  cleanup.push(() => ws.close());
  for (const response of [
    saved,
    await app.inject("/api/settings"),
    await app.inject("/api/state"),
    await update({ defaultNick: "newnick" }),
    await update({ defaultNickServEmail: "me@example.com" }, "PUT"),
  ]) {
    expect(response.statusCode).toBe(200);
    const data = response.json();
    expect(data.settings ?? data).toMatchObject({ hasDefaultNickServPassword: true });
    expect(response.body).not.toContain("defaultNickServPassword");
    expect(response.body).not.toContain(secret);
  }
  const db = new DB(opts.configDir);
  expect(db.settings.defaultNickServPassword).toBe(secret);
  db.sql.close();
  expect((await update({ defaultNickServPassword: "" })).json().hasDefaultNickServPassword).toBe(false);
  expect((await app.inject("/api/settings")).json().hasDefaultNickServPassword).toBe(false);
  await vi.waitFor(() => expect(frames).toMatchObject([
    { type: "init_state", data: { settings: { hasDefaultNickServPassword: true } } },
    { type: "settings_update", data: { hasDefaultNickServPassword: true } },
    { type: "settings_update", data: { hasDefaultNickServPassword: true } },
    { type: "settings_update", data: { hasDefaultNickServPassword: false } },
  ]));
  expect(JSON.stringify(frames)).not.toContain(secret);
  expect(JSON.stringify(frames)).not.toContain("defaultNickServPassword");
});

it("masks pre-existing NickServ credentials when reading old history", async () => {
  const db = new DB((await temp()).configDir);
  cleanup.push(() => db.sql.close());
  const { id } = db.saveNetwork({ host: "localhost" });
  db.message({
    networkId: id, target: "nickserv", type: "privmsg", fromNick: "OldNick",
    text: "identify legacy-secret", timestamp: 1, detectedPacks: [], isMention: false,
  });
  expect(db.history(id, "NickServ")[0].text).toBe("identify ********");
});

it("sends NickServ commands on IRC, prompts on 477 and masks helper and manual messages", async () => {
  const opts = await temp();
  const { server, port } = await listen();
  const app = await buildServer({ ...opts, basePath: "", password: "" });
  cleanup.push(() => app.close());
  const post = (url: string, payload: object) => app.inject({ method: "POST", url, payload });
  const res = await post("/api/networks", {
    host: "127.0.0.1", port, nick: "Me",
    performCommands: ["/msg nickserv IDENTIFY old-secret", "/join #chat"],
  });
  const networkId = res.json().id;
  const path = `/api/networks/${networkId}`;
  const send = (payload: object) => post(path + "/nickserv", payload);
  expect((await send({ action: "register", password: "unused" })).statusCode).toBe(400);
  const frames: ServerEvent[] = [];
  const ws = await app.injectWS("/ws");
  cleanup.push(() => ws.close());
  ws.on("message", (m) => frames.push(JSON.parse(m.toString())));
  const conn = once(server, "connection");
  await post(path + "/connect", {});
  const [peer] = await conn;
  cleanup.push(() => peer.destroy());
  let lines = "";
  peer.on("data", (b: Buffer) => (lines += b.toString()));
  const waitFor = (s: string) => vi.waitFor(() => expect(lines).toContain(s), { interval: 10, timeout: 3000 });
  await waitFor("NICK Me");
  peer.write(":irc.local 001 Me :Welcome\r\n");
  await waitFor("JOIN #chat");
  peer.write(":irc.local 477 Me #chat :Registered nick required\r\n");
  await vi.waitFor(() => expect(frames).toContainEqual({
    type: "nickserv_prompt", data: { networkId, channel: "#chat", reason: "Registered nick required" },
  }));
  expect((await send({ action: "identify", useDefaultPassword: true })).statusCode).toBe(400);
  expect((await send({ action: "verify" })).statusCode).toBe(400);
  await app.inject({
    method: "PATCH", url: "/api/settings", payload: { defaultNickServPassword: "saved-secret" },
  });
  const email = "me@example.com";
  const registered = await send({ action: "register", useDefaultPassword: true, savePerform: true, email });
  expect(registered.json()).toEqual({ ok: true });
  await waitFor("PRIVMSG NickServ :REGISTER saved-secret me@example.com");
  await send({ action: "identify", password: " new-secret ", savePerform: false, saveAsDefault: true, email });
  await waitFor("PRIVMSG NickServ :IDENTIFY new-secret");
  await send({ action: "verify", code: "abc123" });
  await send({ action: "verify", rawCommand: "/msg NickServ VERIFY REGISTER Me def456" });
  await waitFor("PRIVMSG NickServ :VERIFY REGISTER Me abc123");
  await waitFor("PRIVMSG NickServ :VERIFY REGISTER Me def456");
  for (const command of ["IDENTIFY manual-secret", "SET PASSWORD manual-secret", "REGISTER manual-secret"]) {
    await post(path + "/send", { target: "*status", text: "/msg NickServ " + command });
    await waitFor("PRIVMSG NickServ :" + command);
  }
  const db = new DB(opts.configDir);
  cleanup.push(() => db.sql.close());
  expect(db.settings).toMatchObject({ defaultNickServPassword: "new-secret", defaultNickServEmail: email });
  expect(db.network(networkId).performCommands).toEqual(["/join #chat", "/msg NickServ IDENTIFY saved-secret"]);
  expect(db.sql.prepare("SELECT text FROM messages WHERE text LIKE '%-secret%'").all()).toEqual([]);
  const history = await app.inject(path + "/messages?target=NickServ");
  expect(history.json().map((m: Message) => m.text)).toEqual([
    "IDENTIFY ********", "REGISTER ******** me@example.com", "IDENTIFY ********",
    "VERIFY ********", "VERIFY ********", "IDENTIFY ********", "SET PASSWORD ********", "REGISTER ********",
  ]);
  expect(frames).toContainEqual({
    type: "settings_update",
    data: expect.objectContaining({ defaultNickServEmail: email, hasDefaultNickServPassword: true }),
  });
  expect(JSON.stringify(frames)).not.toContain("-secret");
  expect(history.body).not.toContain("-secret");
  expect((await app.inject("/api/state")).body).not.toContain("-secret");
});
it("registers on loopback IRC, waits for JOIN, indexes packs and negotiates CTCP resume", async () => {
  const opts = await temp();
  await fs.writeFile(opts.incompleteDir + "/File.bin", "abc");
  const { server, port } = await listen();
  const app = await buildServer({ ...opts, basePath: "", password: "" });
  cleanup.push(() => app.close());
  const conn = once(server, "connection");
  const res = await app.inject({
    method: "POST",
    url: "/api/networks",
    payload: { host: "127.0.0.1", port, nick: "Me" },
  });
  const networkId = res.json().id;
  const queued = await app.inject({
    method: "POST",
    url: "/api/xdcc/transfers",
    payload: { networkId, channel: "#chat", bot: "Bot", packNumber: 7 },
  });
  expect(queued.json().status).toBe("queued");
  const [peer] = await conn;
  cleanup.push(() => peer.destroy());
  let lines = "";
  peer.on("data", (b: Buffer) => (lines += b.toString()));
  const waitFor = (s: string) =>
    vi.waitFor(() => expect(lines).toContain(s), {
      interval: 10,
      timeout: 2000,
    });
  await waitFor("NICK Me");
  peer.write(":irc.local 001 Me :Welcome\r\n");
  await waitFor("JOIN #chat");
  expect(lines).not.toContain("xdcc send");
  peer.write(
    ":Me!a@b JOIN :#chat\r\n:Bot!a@b PRIVMSG #chat :#7 4x [1.2G] File.bin\r\n",
  );
  await waitFor("PRIVMSG Bot :xdcc send #7");
  peer.write(
    ":Bot!a@b PRIVMSG Me :\x01DCC SEND File.bin 2130706433 4242 7\x01\r\n",
  );
  await waitFor("PRIVMSG Bot :\x01DCC RESUME File.bin 4242 3\x01");
  expect(
    (await app.inject("/api/xdcc/search?source=local&q=File")).json().results[0]
      .packNumber,
  ).toBe(7);
});
it("aborts an active transfer and keeps the acknowledged partial", async () => {
  const opts = await temp(),
    dcc = new DccManager(opts);
  const { server, port } = await listen(),
    conn = once(server, "connection");
  const c = new AbortController();
  const result = dcc.receive(
    parseDcc("id", "bot", "SEND test 2130706433 " + port + " 42"),
    settingsSchema.parse({}),
    () => {},
    () => {},
    c.signal,
  );
  const [socket] = await conn;
  const ack = once(socket, "data");
  socket.write("abc");
  await ack;
  c.abort();
  await expect(result).rejects.toThrow();
  expect(await fs.readFile(opts.incompleteDir + "/test", "utf8")).toBe("abc");
});
it("retries timed out requests up to the configured count", async () => {
  const db = new DB((await temp()).configDir);
  cleanup.push(() => db.sql.close());
  db.updateSettings({ requestTimeoutSec: 1, retryCount: 1 });
  const { id } = db.saveNetwork({ host: "localhost" });
  const irc = {
    ready: () => true,
    say: vi.fn(),
    connect: vi.fn(),
    join: vi.fn(),
    ctcp: vi.fn(),
  };
  const q = new XdccQueueManager(db, irc, () => {});
  cleanup.push(() => q.close());
  const t = q.enqueue(id, "", "bot", 2);
  for (let i = 0; i < 2; i++) {
    t.updatedAt -= 2000;
    q.tick();
  }
  expect(irc.say).toHaveBeenCalledTimes(2);
  expect(t.status).toBe("failed");
});

it("seeds presets once and preserves runtime edits", async () => {
  const { configDir } = await temp();
  const file = path.join(configDir, "presets.yml");
  await seedPresets(configDir);
  expect(await fs.readFile(file, "utf8")).toBe(
    await fs.readFile(path.resolve(__dirname, "../../presets.yml"), "utf8"),
  );
  await fs.writeFile(file, "# user edits");
  await seedPresets(configDir);
  expect(await fs.readFile(file, "utf8")).toBe("# user edits");
});

it("loads custom presets alone with TLS-dependent ports and channels", async () => {
  const { configDir } = await temp();
  await fs.writeFile(
    path.join(configDir, "presets.yml"),
    `
includeBuiltIn: false
presets:
  - {name: A, host: a.example, autoJoin: ["#welcome"]}
  - {name: B, host: b.example, tls: false}
`,
  );
  const result = await loadPresets(
    configDir,
    path.join(configDir, "missing.yml"),
  );
  expect(result.presets).toMatchObject([
    { name: "A", tls: true, port: 6697, autoJoin: ["#welcome"] },
    { name: "B", tls: false, port: 6667 },
  ]);
});

it("prefers runtime over image over built-ins by host and port", async () => {
  const { configDir } = await temp();
  const image = path.join(configDir, "image.yml");
  await fs.writeFile(
    image,
    `
includeBuiltIn: false
presets:
  - {name: Image, host: irc.rizon.net}
  - {name: Alternate, host: irc.rizon.net, port: 7000}
  - {name: ImageLibera, host: irc.libera.chat}
`,
  );
  await fs.writeFile(
    path.join(configDir, "presets.yml"),
    `
includeBuiltIn: true
presets:
  - {name: Runtime, host: IRC.RIZON.NET}
`,
  );
  const result = await loadPresets(configDir, image);
  expect(result.presets).toHaveLength(17);
  expect(result.presets.slice(0, 3).map((p) => p.name)).toEqual([
    "Runtime",
    "Alternate",
    "ImageLibera",
  ]);
  expect(result.presets[3].builtIn).toBe(true);
});

it("allows an intentionally empty preset list", async () => {
  const { configDir } = await temp();
  await fs.writeFile(
    path.join(configDir, "presets.yml"),
    "includeBuiltIn: false\npresets: []",
  );
  const result = await loadPresets(
    configDir,
    path.join(configDir, "missing.yml"),
  );
  expect(result.presets).toEqual([]);
  expect(result.warning).toBeUndefined();
});

it("warns on malformed YAML and skips only invalid entries", async () => {
  const { configDir } = await temp();
  const file = path.join(configDir, "presets.yml");
  const image = path.join(configDir, "missing.yml");
  const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
  cleanup.push(() => warn.mockRestore());
  await fs.writeFile(file, "presets: [");
  const fallback = await loadPresets(configDir, image);
  expect(fallback.warning).toContain("YAML");
  expect(fallback.presets).toHaveLength(16);
  await fs.writeFile(
    file,
    `
includeBuiltIn: false
presets:
  - {name: Bad, host: bad.example, port: 65536}
  - {name: Good, host: good.example}
`,
  );
  const partial = await loadPresets(configDir, image);
  expect(partial.warning).toContain("port");
  expect(partial.presets).toMatchObject([{ name: "Good" }]);
  expect(warn).toHaveBeenCalledTimes(2);
});

it("GET /api/presets reloads runtime edits under BASE_PATH", async () => {
  const opts = await temp();
  const app = await buildServer({ ...opts, basePath: "/irc", password: "" });
  cleanup.push(() => app.close());
  const file = path.join(opts.configDir, "presets.yml");
  await fs.access(file);
  for (const name of ["First", "Second"]) {
    await fs.writeFile(
      file,
      `includeBuiltIn: false\npresets: [{name: ${name}, host: local.example}]`,
    );
    const response = await app.inject("/irc/api/presets");
    expect(response.statusCode).toBe(200);
    expect(response.json()).toMatchObject({
      includeBuiltIn: false,
      configPath: file,
      presets: expect.arrayContaining([expect.objectContaining({ name })]),
    });
  }
});

it("overlays NickServ passwords only while debugShowPasswords is ON and scrubs them when OFF", async () => {
  const opts = await temp();
  const { server, port } = await listen();
  const app = await buildServer({ ...opts, basePath: "", password: "" });
  cleanup.push(() => app.close());
  const conn = once(server, "connection");
  const netRes = await app.inject({
    method: "POST",
    url: "/api/networks",
    payload: { host: "127.0.0.1", port, nick: "Me", autoConnect: true },
  });
  const networkId = netRes.json().id;
  const [peer] = await conn;
  cleanup.push(() => peer.destroy());
  let lines = "";
  peer.on("data", (b: Buffer) => (lines += b.toString()));
  await vi.waitFor(() => expect(lines).toContain("NICK Me"), { interval: 10, timeout: 2000 });
  peer.write(":irc.local 001 Me :Welcome\r\n");
  await vi.waitFor(
    async () =>
      expect(
        (await app.inject("/api/state")).json().states[0].status,
      ).toBe("connected"),
    { interval: 10, timeout: 2000 },
  );

  // 1. Sent BEFORE debug enabled -> stays masked forever (never retroactive)
  await app.inject({
    method: "POST",
    url: `/api/networks/${networkId}/send`,
    payload: { target: "*status", text: "/msg NickServ IDENTIFY oldSecret" },
  });

  // 2. Enable debugShowPasswords -> old stays masked, new shows in overlay ONLY
  await app.inject({
    method: "PATCH",
    url: "/api/settings",
    payload: { debugShowPasswords: true },
  });
  await app.inject({
    method: "POST",
    url: `/api/networks/${networkId}/send`,
    payload: { target: "*status", text: "/msg NickServ IDENTIFY newSecret" },
  });

  const during = (
    await app.inject(`/api/networks/${networkId}/messages?target=NickServ`)
  ).json();
  expect(during[0].text).not.toContain("oldSecret");
  expect(during[0].text).toContain("********");
  expect(during[1].text).toContain("newSecret");

  // SQLite on disk NEVER contains newSecret
  const rawDb = new DB(opts.configDir);
  cleanup.push(() => rawDb.sql.close());
  const diskRows = rawDb.sql
    .prepare("SELECT text FROM messages WHERE target='NickServ'")
    .all() as { text: string }[];
  expect(diskRows.every((r) => !r.text.includes("newSecret"))).toBe(true);

  // 3. Disable debugShowPasswords -> emits messages_masked and scrubs history
  const ws = await app.injectWS("/ws");
  const maskedEv = new Promise<any>((resolve) =>
    ws.on("message", (raw: Buffer) => {
      const ev = JSON.parse(raw.toString());
      if (ev.type === "messages_masked") resolve(ev.data);
    }),
  );
  await app.inject({
    method: "PATCH",
    url: "/api/settings",
    payload: { debugShowPasswords: false },
  });
  const updates = await maskedEv;
  expect(updates).toHaveLength(1);
  expect(updates[0].text).toContain("********");
  expect(updates[0].text).not.toContain("newSecret");
  ws.close();

  const after = (
    await app.inject(`/api/networks/${networkId}/messages?target=NickServ`)
  ).json();
  expect(after[1].text).not.toContain("newSecret");
  expect(after[1].text).toContain("********");
});

async function sessionFixture(autoConnect = false) {
  const opts = { ...(await temp()), basePath: "", password: "" };
  const { server, port } = await listen();
  const db = new DB(opts.configDir);
  const network = db.saveNetwork({
    host: "127.0.0.1",
    port,
    nick: "Me",
    autoConnect,
    autoJoin: autoConnect ? ["#default"] : [],
  });
  db.sql.close();
  const file = path.join(opts.configDir, "session.yml");
  const read = async () => parse(await fs.readFile(file, "utf8")).networks;
  async function start() {
    const app = await buildServer(opts);
    cleanup.push(() => app.close());
    return app;
  }
  async function register(manual = false) {
    const connection = once(server, "connection");
    const app = await start();
    if (manual)
      await app.inject({
        method: "POST",
        url: `/api/networks/${network.id}/connect`,
      });
    const [peer] = await connection;
    cleanup.push(() => peer.destroy());
    let lines = "";
    peer.on("data", (chunk: Buffer) => (lines += chunk.toString()));
    const waitFor = (text: string) =>
      vi.waitFor(() => expect(lines).toContain(text), { interval: 10 });
    await waitFor("NICK Me");
    peer.write(":irc.local 001 Me :Welcome\r\n");
    return { app, peer, waitFor, lines: () => lines };
  }
  return { file, network, read, start, register };
}

it("persists self membership, restores pending joins and honors hand edits", async () => {
  const { file, read, register, start, network } = await sessionFixture();
  const first = await register(true);
  first.peer.write(
    ":Me!a@b JOIN :#keep\r\n:Me!a@b JOIN :#part\r\n:Me!a@b JOIN :#kick\r\n:Other!a@b JOIN :#other\r\n",
  );
  await vi.waitFor(async () =>
    expect(await read()).toEqual([
      {
        id: network.id,
        host: network.host,
        name: network.name,
        connected: true,
        channels: ["#keep", "#part", "#kick"],
      },
    ]),
  );
  first.peer.write(":Me!a@b PART #part\r\n:Op!a@b KICK #kick Me :bye\r\n");
  await vi.waitFor(async () =>
    expect((await read())[0].channels).toEqual(["#keep"]),
  );
  const saved = await fs.readFile(file, "utf8");
  expect(saved).toContain('"#keep"');
  await first.app.close();
  expect(await fs.readFile(file, "utf8")).toBe(saved);

  const second = await register();
  await second.waitFor("JOIN #keep");
  // Drop the socket before the server acknowledges the saved channel.
  second.peer.destroy();
  await vi.waitFor(async () => {
    const state = (await second.app.inject("/api/state")).json();
    expect(state.states[0].status).toBe("reconnecting");
  });
  await second.app.close();
  expect(await fs.readFile(file, "utf8")).toBe(saved);

  await fs.writeFile(
    file,
    'networks:\n  - host: 127.0.0.1\n    channels: [" edited ", "#EDITED", ""]\n',
  );
  const third = await register();
  await third.waitFor("JOIN #edited");
  expect(third.lines()).not.toContain("#keep");
  await vi.waitFor(async () =>
    expect((await read())[0].channels).toEqual(["#edited"]),
  );
  await third.app.inject({
    method: "POST",
    url: `/api/networks/${network.id}/send`,
    payload: { target: "#edited", text: "/part" },
  });
  await third.waitFor("PART #edited");
  await third.app.close();
  expect((await read())[0].channels).toEqual([]);

  await fs.unlink(file);
  const app = await start();
  expect((await app.inject("/api/state")).json().states[0].status).toBe(
    "disconnected",
  );
});

it("respects explicit disconnect, deletion and SQLite defaults after removing session.yml", async () => {
  const { file, read, register, start, network } = await sessionFixture(true);
  await fs.writeFile(
    file,
    'networks: [{host: 127.0.0.1, channels: ["#saved"]}]',
  );
  const first = await register();
  await first.waitFor("JOIN #default");
  await first.waitFor("JOIN #saved");
  const url = "/api/networks/" + network.id;
  await first.app.inject({ method: "POST", url: url + "/disconnect" });
  await first.app.close();
  expect((await read())[0].connected).toBe(false);
  const stopped = await start();
  expect((await stopped.inject("/api/state")).json().states[0].status).toBe(
    "disconnected",
  );
  await stopped.close();

  await fs.unlink(file);
  const next = await register();
  await next.waitFor("JOIN #default");
  expect(next.lines()).not.toContain("#saved");
  await next.app.inject({ method: "DELETE", url });
  await next.app.close();
  expect(await read()).toEqual([]);
});

it("warns about malformed session YAML and falls back to SQLite", async () => {
  const { file, register } = await sessionFixture(true);
  await fs.writeFile(file, "networks: [");
  const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
  cleanup.push(() => warn.mockRestore());
  const { waitFor } = await register();
  await waitFor("JOIN #default");
  expect(warn).toHaveBeenCalledWith(expect.stringContaining("session.yml"));
});

it("prefers session IDs over case-insensitive host matches", async () => {
  const { configDir } = await temp();
  const db = new DB(configDir);
  const a = db.saveNetwork({ host: "irc.local" });
  const b = db.saveNetwork({ host: "irc.local" });
  db.sql.close();
  await fs.writeFile(
    path.join(configDir, "session.yml"),
    `networks:
  - host: IRC.LOCAL
    channels: [room, "#ROOM", null, " ", "&local"]
  - id: ${a.id}
    connected: false
`,
  );
  const session = await loadSession(configDir, [a, b]);
  expect(session?.get(a.id)).toEqual({ connected: false, channels: [] });
  expect(session?.get(b.id)).toEqual({
    connected: true,
    channels: ["#room", "&local"],
  });
});
