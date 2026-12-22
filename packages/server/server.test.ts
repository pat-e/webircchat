import { loadRequestRules, seedRequestRules } from "./src/requestRules";
import { AlertManager } from "./src/alerts";
import { parseWaitDurationSeconds, type Message, type ServerEvent } from "@webircchat/shared";
import { it, expect, afterEach, vi } from "vitest";
import { once } from "node:events";
import { randomBytes } from "node:crypto";
import { parse, stringify } from "yaml";
import { loadSession } from "./src/session";
import { execFileSync } from "node:child_process";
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
import {
  extractArchive,
  isSupportedArchive,
  parseExtractPasswords,
  saveExtractPasswordsFile,
  validateEntries,
} from "./src/xdcc/extractor";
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
async function activeDownload(total: number | null, settings = {}) {
  const opts = await temp();
  const { server, port } = await listen();
  const conn = once(server, "connection");
  const controller = new AbortController();
  const result = new DccManager(opts).receive(
    parseDcc("id", "bot", `SEND test 2130706433 ${port} ${total ?? ""}`),
    settingsSchema.parse(settings),
    () => {},
    () => {},
    AbortSignal.any([controller.signal, AbortSignal.timeout(4000)]),
  );
  const [peer] = (await conn) as [net.Socket];
  cleanup.push(() => peer.destroy());
  return {
    peer,
    result,
    controller,
    partial: path.join(opts.incompleteDir, "test"),
  };
}

it("preserves byte order across multiple DCC batches and a partial final write", async () => {
  const payload = randomBytes(12 * 1024 * 1024 + 457);
  const { peer, result } = await activeDownload(payload.length);
  const acks: Buffer[] = [];
  peer.on("data", (chunk) => acks.push(chunk));
  const end = once(peer, "end");
  const step = 37 * 1024 + 3;
  for (let i = 0; i < payload.length; i += step) {
    if (!peer.write(payload.subarray(i, i + step))) await once(peer, "drain");
  }
  const done = await result;
  await end;
  const bytes = Buffer.concat(acks);
  expect(bytes.readUInt32BE(bytes.length - 4)).toBe(payload.length);
  expect(done.receivedBytes).toBe(payload.length);
  expect((await fs.readFile(done.localPath)).equals(payload)).toBe(true);
});

it.each([0, null])(
  "sends a final ACK for a DCC offer of size %s",
  async (total) => {
    const { peer, result } = await activeDownload(total);
    const ack = once(peer, "data");
    const payload = total === null ? "unknown length" : "";
    if (total === null) peer.end(payload);
    const done = await result;
    expect((await ack)[0].readUInt32BE()).toBe(payload.length);
    expect(await fs.readFile(done.localPath, "utf8")).toBe(payload);
  },
);

it("rejects a DCC chunk exceeding the offered size", async () => {
  const { peer, result } = await activeDownload(2);
  peer.write("abc");
  await expect(result).rejects.toThrow("DCC size exceeded");
});

it("flushes a short DCC send to the partial file before rejecting EOF", async () => {
  const { peer, result, partial } = await activeDownload(10);
  peer.end("abc");
  await expect(result).rejects.toThrow("Incomplete DCC transfer");
  expect(await fs.readFile(partial, "utf8")).toBe("abc");
});

it("drains short writes before closing a partial file on abort", async () => {
  const open = fs.open;
  const spy = vi.spyOn(fs, "open").mockImplementationOnce(async (...args) => {
    const file = await open(...args);
    const writev = file.writev.bind(file);
    vi.spyOn(file, "writev").mockImplementationOnce(async (chunks) => {
      // Simulate a short write ending inside the final buffer.
      const last = chunks.at(-1) as Buffer;
      const writing = writev([
        ...chunks.slice(0, -1),
        last.subarray(0, last.length >> 1),
      ]);
      controller.abort();
      return writing;
    });
    return file;
  });
  cleanup.push(() => spy.mockRestore());
  const payload = randomBytes(256 * 1024);
  const { peer, controller, result, partial } = await activeDownload(
    payload.length,
  );
  peer.write(payload);
  await expect(result).rejects.toMatchObject({ name: "AbortError" });
  expect((await fs.readFile(partial)).equals(payload)).toBe(true);
});

it("aborts during DCC throttling without publishing the completed bytes", async () => {
  const payload = Buffer.alloc(8192, 0x61);
  const { peer, controller, result, partial } = await activeDownload(
    payload.length,
    { speedLimitKBps: 1 },
  );
  peer.write(payload);
  await vi.waitFor(async () =>
    expect((await fs.stat(partial)).size).toBe(payload.length),
  );
  controller.abort();
  await expect(result).rejects.toMatchObject({ name: "AbortError" });
  expect((await fs.readFile(partial)).equals(payload)).toBe(true);
});

it("rejects idle DCC sockets", async () => {
  const { result } = await activeDownload(42, { requestTimeoutSec: 1 });
  await expect(result).rejects.toThrow("DCC idle timeout");
});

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
it.each([3, 100])(
  "indexes packs and prunes per target with history limit %i",
  async (limit) => {
    const db = new DB((await temp()).configDir);
    cleanup.push(() => db.sql.close());
    const original = config.history;
    cleanup.push(() => {
      config.history = original;
    });
    config.history = limit;
    const { id } = db.saveNetwork({ host: "localhost" });
    const line = (i: number, target: string): Omit<Message, "id"> => ({
      networkId: id,
      target,
      type: "privmsg",
      fromNick: "Bot",
      timestamp: i,
      text: String(i),
      isMention: false,
      detectedPacks: [
        { bot: "Bot", packNumber: 1, filename: `${i}.bin`, size: "1.5M" },
      ],
    });
    db.message(line(0, "#other"));
    const history = () => db.history(id, "#packs", undefined, 500);
    for (let i = 1; i < 200; i++)
      db.message(line(i, i % 2 ? "#packs" : "#PACKS"));
    expect(history()).toHaveLength(limit < 100 ? limit : 199);
    const latest = db.message(line(200, "#PACKS"));
    const kept = history();
    expect(kept).toHaveLength(limit);
    expect(kept[0].timestamp).toBe(201 - limit);
    expect(kept.at(-1)).toEqual(latest);
    expect(db.history(id, "#other")).toHaveLength(1);
    expect(db.packCount()).toBe(1);
    expect(db.packInfo(id, "bot", 1)).toEqual({
      filename: "200.bin",
      sizeBytes: 1572864,
    });

    // Fail after the message insert and first upsert. Neither should survive.
    db.sql.exec(`CREATE TRIGGER reject_pack BEFORE INSERT ON channel_packs
    WHEN NEW.packNumber=2 BEGIN SELECT RAISE(ABORT, 'bad pack'); END`);
    const bad = line(201, "#packs");
    bad.detectedPacks.push({ bot: "Bot", packNumber: 2, filename: "bad.bin" });
    expect(() => db.message(bad)).toThrow("bad pack");
    expect(history()).toEqual(kept);
    expect(db.packInfo(id, "Bot", 1)?.filename).toBe("200.bin");
  },
);

it("matches every literal pack search term across filename, bot and channel", async () => {
  const db = new DB((await temp()).configDir);
  cleanup.push(() => db.sql.close());
  const { id } = db.saveNetwork({ host: "localhost" });
  const bot = "TS-HD|US|FATBOY";
  db.message({
    networkId: id,
    target: "#ANNOUNCE",
    type: "privmsg",
    fromNick: bot,
    text: "packs",
    timestamp: Date.now(),
    isMention: false,
    detectedPacks: [
      { bot, packNumber: 1, filename: "Wildwood.2026.German.5.1.MD.DL.1080p.WEB.h264-LiNEUP.mkv" },
      { bot, packNumber: 2, filename: "Sample_100%\\Test.mkv" },
    ],
  });
  const search = (q: string) => db.search(q).map((pack) => pack.packNumber);
  expect(search("wildwood German")).toEqual([1]);
  expect(search("german wildwood")).toEqual([1]);
  expect(search("  1080p\twildwood  #announce german ")).toEqual([1]);
  expect(search("wildwood FATBOY")).toEqual([1]);
  expect(search("wildwood French")).toEqual([]);
  for (const literal of ["%", "_", "\\"]) {
    expect(search("FATBOY " + literal)).toEqual([2]);
  }
  expect(search("  \t ")).toHaveLength(2);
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
  const q = new XdccQueueManager(db, irc, () => {}, undefined, undefined, 0);
  cleanup.push(() => q.close());
  const t = q.enqueue(id, "", "bot", 2);
  for (let i = 0; i < 2; i++) {
    t.updatedAt -= 2000;
    q.tick();
  }
  expect(irc.say).toHaveBeenCalledTimes(2);
  expect(t.status).toBe("failed");
  expect(db.alerts()).toMatchObject([{ key: `xdcc:${t.id}`, title: "Download failed", count: 1 }]);
  q.retry(t.id);
  expect(db.alerts()[0]).toMatchObject({ status: "resolved", resolutionNote: "Retrying" });
});

it("seeds request rules once and upgrades only the empty legacy template", async () => {
  const { configDir } = await temp();
  const file = path.join(configDir, "request-rules.yml");
  await seedRequestRules(configDir);
  expect(await fs.readFile(file, "utf8")).toBe(
    await fs.readFile(path.resolve(__dirname, "../../request-rules.yml"), "utf8"),
  );
  await fs.writeFile(file, "# user edits");
  await seedRequestRules(configDir);
  expect(await fs.readFile(file, "utf8")).toBe("# user edits");
  await fs.writeFile(file, "includeBuiltIn: true\nrules: []");
  expect(loadRequestRules(configDir)).toMatchObject({ rules: [], warning: undefined });
  await seedRequestRules(configDir);
  expect(loadRequestRules(configDir).rules).toHaveLength(3);
  await fs.writeFile(file, "rules: []");
  await seedRequestRules(configDir);
  expect(loadRequestRules(configDir).rules).toEqual([]);
  await fs.unlink(file);
  expect(loadRequestRules(configDir).rules).toHaveLength(3);
});

it("uses only runtime request rules when present", async () => {
  const { configDir } = await temp();
  const image = path.join(configDir, "image.yml");
  await fs.writeFile(image, 'rules: [{announceChannel: "#other", requestChannel: "#image", commandPrefix: "!get"}]');
  await fs.writeFile(path.join(configDir, "request-rules.yml"), `rules:
  - host: " Example.NET "
    announceChannel: " #ANNOUNCE "
    requestChannel: " #custom "
    commandPrefix: " !fetch "
    sslCommandPrefix: " !secure "
`);
  const { rules, warning } = loadRequestRules(configDir, image);
  expect(warning).toBeUndefined();
  expect(rules).toHaveLength(1);
  expect(rules[0]).toMatchObject({
    host: "Example.NET", announceChannel: "#ANNOUNCE", requestChannel: "#custom",
    commandPrefix: "!fetch", sslCommandPrefix: "!secure",
    note: "Packs announced in #ANNOUNCE are requested manually in #custom using !fetch.",
  });
});

it("warns on malformed YAML and skips only invalid request rules", async () => {
  const { configDir } = await temp();
  const file = path.join(configDir, "request-rules.yml");
  const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
  cleanup.push(() => warn.mockRestore());
  await fs.writeFile(file, "rules: [");
  const fallback = loadRequestRules(configDir);
  expect(fallback.rules).toEqual([]);
  expect(fallback.warning).toContain("YAML");
  expect(warn).toHaveBeenCalledWith(fallback.warning);
  await fs.writeFile(file, `includeBuiltIn: false
rules:
  - {announceChannel: packs, requestChannel: "#chat", commandPrefix: "!get"}
  - {announceChannel: "#packs", requestChannel: "#chat", commandPrefix: "!get", note: " Ask here "}
`);
  const partial = loadRequestRules(configDir);
  expect(partial.warning).toContain("skipped rule 1");
  expect(partial.rules).toMatchObject([{ note: "Ask here" }]);
});

it("GET /api/request-rules and state reload runtime edits under BASE_PATH", async () => {
  const opts = await temp();
  const app = await buildServer({ ...opts, basePath: "/irc", password: "" });
  cleanup.push(() => app.close());
  const file = path.join(opts.configDir, "request-rules.yml");
  await fs.access(file);
  for (const commandPrefix of ["!fetch", "!get"]) {
    const rule = { announceChannel: "#packs", requestChannel: "#chat", commandPrefix };
    await fs.writeFile(file, stringify({ includeBuiltIn: false, rules: [rule] }));
    const response = await app.inject("/irc/api/request-rules");
    expect(response.statusCode).toBe(200);
    expect(response.json()).toMatchObject({
      configPath: file, rules: [rule],
    });
    const snapshot = await app.inject("/irc/api/state");
    expect(snapshot.json().requestRules).toEqual(response.json().rules);
  }
});

it("seeds presets once and preserves runtime edits", async () => {
  const { configDir } = await temp();
  const file = path.join(configDir, "presets.yml");
  await seedPresets(configDir);
  expect(await fs.readFile(path.join(configDir, "presets_manual.yml"), "utf8")).toBe(
    await fs.readFile(path.resolve(__dirname, "../../presets_manual.yml"), "utf8"),
  );
  expect((await loadPresets(configDir)).presets).toHaveLength(15);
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

it("moves legacy custom presets to the manual file before restoring defaults", async () => {
  const { configDir } = await temp();
  const custom = { name: "Mine", host: "mine.example", autoJoin: ["#chat"] };
  const file = path.join(configDir, "presets.yml");
  await fs.writeFile(file, stringify({ includeBuiltIn: true, presets: [custom] }));
  await seedPresets(configDir);
  const result = await loadPresets(configDir);
  expect(result.presets).toHaveLength(16);
  expect(parse(await fs.readFile(result.manualPath, "utf8"))).toEqual({
    includeDefaults: true, presets: [custom],
  });
  const legacy = "includeBuiltIn: true\npresets: []";
  await fs.writeFile(file, legacy);
  await seedPresets(configDir);
  expect(await fs.readFile(file, "utf8")).toBe(legacy);
  expect((await loadPresets(configDir)).presets).toMatchObject([{ ...custom, builtIn: false }]);
});

it("overrides defaults by case-insensitive host and port and can hide defaults", async () => {
  const { configDir } = await temp();
  const { configPath, manualPath, presets, warning } = await loadPresets(configDir);
  expect(presets).toHaveLength(15);
  expect(warning).toBeUndefined();
  await fs.writeFile(configPath, `presets:
  - {name: Default, host: irc.example.net}
  - {name: Alternate, host: irc.example.net, port: 7000}
`);
  const custom = { name: "Manual", host: "IRC.EXAMPLE.NET" };
  await fs.writeFile(manualPath, stringify({ presets: [custom] }));
  expect((await loadPresets(configDir)).presets).toMatchObject([
    { ...custom, builtIn: false }, { name: "Alternate", builtIn: true },
  ]);
  for (const flag of ["includeDefaults", "includeBuiltIn"]) {
    await fs.writeFile(manualPath, stringify({ [flag]: false, presets: [custom] }));
    expect(await loadPresets(configDir)).toMatchObject({
      includeDefaults: false, presets: [{ ...custom, builtIn: false }],
    });
  }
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
  expect(fallback.presets).toEqual([]);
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
      includeDefaults: true,
      manualPath: path.join(opts.configDir, "presets_manual.yml"),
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

it("masks passwords echoed back in incoming NickServ replies", async () => {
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
    async () => expect((await app.inject("/api/state")).json().states[0].status).toBe("connected"),
    { interval: 10, timeout: 2000 },
  );
  peer.write(
    ":NickServ!services@irc.local NOTICE Me :\x02Me\x02 is now registered to user@example.com, with the password \x02EchoedPass!23\x02.\r\n",
  );
  await vi.waitFor(async () => {
    const msgs = (await app.inject(`/api/networks/${networkId}/messages?target=NickServ`)).json();
    expect(msgs.length).toBe(1);
    expect(msgs[0].text).not.toContain("EchoedPass!23");
    expect(msgs[0].text).toContain("with the password \x02********\x02.");
  }, { interval: 10, timeout: 2000 });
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
  return { file, network, read, start, register, server };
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

async function queueFixture() {
  const opts = await temp();
  const db = new DB(opts.configDir);
  cleanup.push(() => db.sql.close());
  const { id: networkId } = db.saveNetwork({ host: "localhost" });
  const irc = {
    ready: vi.fn(() => false),
    say: vi.fn(),
    connect: vi.fn(),
    join: vi.fn(),
    ctcp: vi.fn(),
  };
  const push = vi.fn();
  const file = path.join(opts.configDir, "downloads-queue.yml");
  const read = async () => parse(await fs.readFile(file, "utf8")).downloads;
  const start = () => {
    const q = new XdccQueueManager(db, irc, push, new DccManager(opts), opts.configDir);
    cleanup.push(() => q.close());
    return q;
  };
  return { db, irc, push, networkId, file, read, start, opts };
}

it("does not serve completed transfers over HTTP", async () => {
  const { db, networkId, start, opts } = await queueFixture();
  const q = start();
  const transfer = q.enqueue(networkId, "", "Bot", 1);
  q.close();
  const localPath = path.join(opts.downloadDir, "done.bin");
  await fs.mkdir(opts.downloadDir, { recursive: true });
  await fs.writeFile(localPath, "completed");
  db.saveTransfer({ ...transfer, status: "completed", completedAt: 123, localPath });

  const app = await buildServer({ ...opts, basePath: "", password: "" });
  cleanup.push(() => app.close());
  expect((await app.inject("/api/xdcc/transfers")).json()).toContainEqual(
    expect.objectContaining({ id: transfer.id, status: "completed", localPath }),
  );
  expect((await app.inject(`/api/downloads/${transfer.id}/file`)).statusCode).toBe(404);
});

it("snapshots pending packs, flushes changes on close and restores only opted-in requests", async () => {
  const { db, irc, push, networkId, read, start } = await queueFixture();
  const q = start();
  irc.ready.mockReturnValue(true);
  const a = q.enqueue(networkId, "#files", "A", 1);
  const b = q.enqueue(networkId, "#files", "B", 2);
  q.notice(networkId, "A", "Queue position 5");
  await vi.waitFor(async () => expect(await read()).toEqual(
    [a, b].map(({ id, channel, bot, packNumber }) => ({
      id, networkId, channel, bot, packNumber, filename: "", autoResume: false,
    })),
  ));
  q.setAutoResume(b.id, true);
  expect(push).toHaveBeenLastCalledWith("transfer_update", expect.objectContaining({ id: b.id, autoResume: true }));
  q.close();
  expect((await read())[1].autoResume).toBe(true);
  expect(db.transfers().map((t) => t.autoResume)).toEqual([false, true]);
  const next = start();
  expect(next.get(a.id)).toMatchObject({
    status: "paused", queuePosition: null, autoResume: false,
    statusMessage: "Paused after restart — click Resume to continue",
  });
  expect(next.get(b.id)).toMatchObject({ status: "queued", autoResume: true });
  irc.say.mockClear();
  next.tick();
  expect(irc.say).toHaveBeenCalledTimes(1);
  expect(irc.say).toHaveBeenCalledWith(networkId, "B", "xdcc send #2");
});

it("keeps partial data through pause, DCC RESUME and shutdown of a live download", async () => {
  const { irc, networkId, read, start, opts } = await queueFixture();
  irc.ready.mockReturnValue(true);
  const { server, port } = await listen();
  const q = start();
  const t = q.enqueue(networkId, "", "Bot", 42);
  const offer = "DCC SEND part.bin 2130706433 " + port + " 10";
  const first = once(server, "connection");
  q.handleDcc(networkId, "Bot", offer);
  const [peer] = await first;
  cleanup.push(() => peer.destroy());
  const ack = once(peer, "data");
  peer.write("abc");
  await ack;
  q.pause(t.id);
  expect(t.status).toBe("paused");
  expect(await fs.readFile(path.join(opts.incompleteDir, "part.bin"), "utf8")).toBe("abc");
  q.resume(t.id);
  await vi.waitFor(() => expect(t.status).toBe("requesting"));
  q.handleDcc(networkId, "Bot", offer);
  await vi.waitFor(() => expect(irc.ctcp).toHaveBeenCalledWith(networkId, "Bot", "DCC RESUME part.bin " + port + " 3"));
  const second = once(server, "connection");
  q.handleDcc(networkId, "Bot", "DCC ACCEPT part.bin " + port + " 3");
  const [resumed] = await second;
  cleanup.push(() => resumed.destroy());
  await vi.waitFor(() => expect(t.status).toBe("downloading"));
  const closed = once(resumed, "close");
  q.close();
  await closed;
  expect(await read()).toMatchObject([{ id: t.id, filename: "part.bin" }]);
  expect(start().get(t.id)).toMatchObject({ status: "paused", receivedBytes: 3, speedBps: 0 });
});

it("clears unfinished downloads when the snapshot is deleted and preserves history", async () => {
  const { db, networkId, file, read, start } = await queueFixture();
  const q = start();
  const [a, b, c, d] = [1, 2, 3, 4].map((n) => q.enqueue(networkId, "", "Bot", n));
  q.pause(a.id);
  q.setAutoResume(b.id, true);
  q.close();
  db.saveTransfer({ ...c, status: "completed", completedAt: 123 });
  db.saveTransfer({ ...d, status: "failed", error: "No pack" });
  await fs.unlink(file);
  const next = start();
  for (const t of [a, b])
    expect(next.get(t.id)).toMatchObject({
      status: "cancelled", statusMessage: "Cleared (downloads-queue.yml removed)",
    });
  expect(next.get(c.id)).toMatchObject({ status: "completed", completedAt: 123 });
  expect(next.get(d.id)).toMatchObject({ status: "failed", error: "No pack" });
  expect(await read()).toEqual([]);
});

it("honors edits, additions and removals in the stopped download queue", async () => {
  const { db, networkId, file, read, start } = await queueFixture();
  const q = start();
  const a = q.enqueue(networkId, "", "Bot", 1);
  const b = q.enqueue(networkId, "", "Bot", 2);
  q.close();
  const [row] = await read();
  await fs.writeFile(file, stringify({ downloads: [
    { ...row, autoResume: true },
    { networkId, id: "extra", channel: "#room", bot: "Other", packNumber: 3 },
  ] }));
  const next = start();
  expect(next.get(a.id)).toMatchObject({ status: "queued", autoResume: true });
  expect(next.get(b.id)).toMatchObject({ status: "cancelled", statusMessage: "Removed from downloads-queue.yml" });
  expect(next.get("extra")).toMatchObject({ status: "paused", autoResume: false, packNumber: 3 });
  expect(db.transfers()).toEqual(next.items);
  next.setAutoResumeAll(true);
  next.close();
  expect(await read()).toMatchObject([{ id: a.id, autoResume: true }, { id: "extra", autoResume: true }]);
  expect(db.transfers().map((t) => t.autoResume)).toEqual([true, false, true]);
});

it("migrates a legacy SQLite queue once without mistaking the upgrade for a deletion", async () => {
  const { db, networkId, irc, opts, read } = await queueFixture();
  const old = new XdccQueueManager(db, irc, () => {});
  const t = old.enqueue(networkId, "", "Bot", 1);
  old.close();
  db.sql.exec("ALTER TABLE xdcc_transfers DROP COLUMN autoResume");
  const migrated = new DB(opts.configDir);
  cleanup.push(() => migrated.sql.close());
  expect(migrated.transfers()[0].autoResume).toBe(false);
  const q = new XdccQueueManager(migrated, irc, () => {}, undefined, opts.configDir);
  cleanup.push(() => q.close());
  expect(q.get(t.id).status).toBe("paused");
  expect(await read()).toMatchObject([{ id: t.id, autoResume: false }]);
});

it("pauses safely on malformed queue YAML without overwriting it on close", async () => {
  const { networkId, file, start } = await queueFixture();
  const q = start();
  const t = q.enqueue(networkId, "", "Bot", 1);
  q.setAutoResume(t.id, true);
  q.close();
  await fs.writeFile(file, "downloads: [");
  const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
  cleanup.push(() => warn.mockRestore());
  const next = start();
  expect(next.get(t.id).status).toBe("paused");
  expect(warn).toHaveBeenCalledWith(expect.stringContaining("downloads-queue.yml"));
  next.close();
  expect(await fs.readFile(file, "utf8")).toBe("downloads: [");
});

it("keeps paused packs offline and supports individual and bulk queue controls over REST", async () => {
  const { file, network, start, server } = await sessionFixture();
  const queuePath = path.join(path.dirname(file), "downloads-queue.yml");
  const downloads = ["one", "two"].map((id, i) => ({
    id, networkId: network.id, bot: "Bot", channel: "#" + id, packNumber: i + 1,
  }));
  await fs.writeFile(queuePath, stringify({ downloads }));
  const app = await start();
  const url = "/api/xdcc/transfers";
  const post = (suffix: string, payload?: object) => app.inject({ method: "POST", url: url + suffix, payload });
  const state = async () => (await app.inject("/api/state")).json();
  expect((await state()).states[0].status).toBe("disconnected");
  expect((await post("/auto-resume", { enabled: "yes" })).statusCode).toBe(400);
  const patch = await app.inject({ method: "PATCH", url: url + "/one", payload: { autoResume: true } });
  expect(patch.json()).toMatchObject({ status: "paused", autoResume: true });
  expect((await post("/auto-resume", { enabled: true })).statusCode).toBe(200);
  expect((await state()).transfers).toMatchObject([{ autoResume: true }, { autoResume: true }]);
  expect((await state()).states[0].status).toBe("disconnected");
  const connection = once(server, "connection");
  expect((await post("/one/resume")).json().status).toBe("queued");
  const [peer] = await connection;
  cleanup.push(() => peer.destroy());
  let lines = "";
  peer.on("data", (chunk: Buffer) => (lines += chunk.toString()));
  await vi.waitFor(() => expect(lines).toContain("NICK Me"));
  peer.write(":irc.local 001 Me :Welcome\r\n");
  await vi.waitFor(() => expect(lines).toContain("JOIN #one"));
  expect(lines).not.toContain("JOIN #two");
  expect((await post("/one/pause")).json().status).toBe("paused");
  expect((await post("/resume-all")).statusCode).toBe(200);
  await vi.waitFor(() => expect(lines).toContain("JOIN #two"));
  expect((await state()).transfers).toMatchObject([{ status: "queued" }, { status: "queued" }]);
  expect((await post("/auto-resume", { enabled: false })).statusCode).toBe(200);
  await app.close();
  expect(parse(await fs.readFile(queuePath, "utf8")).downloads).toMatchObject([
    { autoResume: false }, { autoResume: false },
  ]);
});

it("connects and joins only for opted-in packs at startup", async () => {
  const { file, network, register } = await sessionFixture();
  const queuePath = path.join(path.dirname(file), "downloads-queue.yml");
  const pack = { networkId: network.id, bot: "Bot" };
  await fs.writeFile(queuePath, stringify({
    downloads: [
      { ...pack, channel: "#quiet", packNumber: 1 },
      { ...pack, channel: "#ready", packNumber: 2, autoResume: true },
    ],
  }));
  const { peer, waitFor, lines, app } = await register();
  await waitFor("JOIN #ready");
  peer.write(":Me!a@b JOIN :#ready\r\n");
  await waitFor("PRIVMSG Bot :xdcc send #2");
  expect(lines()).not.toContain("JOIN #quiet");
  expect(lines()).not.toContain("xdcc send #1");
  const transfers = (await app.inject("/api/xdcc/transfers")).json();
  expect(transfers).toMatchObject([
    { status: "paused", autoResume: false },
    { status: "requesting", autoResume: true },
  ]);
  expect(parse(await fs.readFile(queuePath, "utf8")).downloads).toMatchObject(
    transfers.map(({ id }: { id: string }) => ({ id })),
  );
});

it("completes fast DCC transfers even when the sender never reads intermediate ACKs", async () => {
  const opts = await temp(),
    dcc = new DccManager(opts);
  const { server, port } = await listen();
  const total = 4 * 1024 * 1024;
  const o = parseDcc("id", "bot", `DCC SEND big.bin 2130706433 ${port} ${total}`);
  const conn = once(server, "connection");
  const result = dcc.receive(
    o,
    settingsSchema.parse({}),
    () => {},
    () => {},
    AbortSignal.timeout(5000),
  );
  const [socket] = await conn;
  // Simulate an iroffer sender that blasts chunks without reading ACKs
  socket.pause();
  const chunk = Buffer.alloc(16 * 1024, 0x61);
  for (let sent = 0; sent < total; sent += chunk.length) {
    if (!socket.write(chunk)) await once(socket, "drain");
  }
  const done = await result;
  expect((await fs.stat(done.localPath)).size).toBe(total);
});

it("supports DCC SSEND parsing, Smart Paste ssend, fallback to plain send, and retry backoff", async () => {
  const parsed = parseDcc(
    "id",
    "zombie-alpha",
    'DCC SSEND "movie.mkv" 2130706433 45000 1024',
  );
  expect(parsed).toMatchObject({
    filename: "movie.mkv",
    port: 45000,
    totalBytes: 1024,
    ssl: true,
    accept: false,
  });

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
  const q = new XdccQueueManager(db, irc, () => {}, new DccManager(), undefined, 5000);
  cleanup.push(() => q.close());
  const [t] = q.importSmartPaste("/msg zombie-alpha xdcc ssend #1", id);
  expect(irc.say).toHaveBeenCalledWith(id, "zombie-alpha", "xdcc ssend #1");
  // Bot rejects ssend -> automatically falls back to plain xdcc send
  q.notice(id, "zombie-alpha", "** Unknown command: SSEND");
  expect(irc.say).toHaveBeenLastCalledWith(id, "zombie-alpha", "xdcc send #1");
  // Simulate transfer timeout -> should queue with backoff instead of immediately resending
  t.updatedAt = Date.now() - 120_000;
  irc.say.mockClear();
  q.tick();
  expect(t.status).toBe("queued");
  expect(t.statusMessage).toContain("retrying in 5s");
  expect(irc.say).not.toHaveBeenCalled();

  // If a bot also rejects plain xdcc send with "unsupported", fail immediately without hammering retries
  const t2 = q.enqueue(id, "#chan", "beast-bot", 5);
  expect(t2.status).toBe("requesting");
  q.notice(id, "beast-bot", "Sorry, this command is unsupported");
  expect(t2.status).toBe("failed");
});

it("waits for NickServ identification before auto-joining channels and suppresses pre-registration 451 toasts", async () => {
  const opts = await temp();
  const { server, port } = await listen();
  const app = await buildServer({ ...opts, basePath: "", password: "" });
  cleanup.push(() => app.close());
  const events: ServerEvent[] = [];
  const ws = await app.injectWS("/ws", {}, {
    onInit: (socket) => socket.on("message", (m) => events.push(JSON.parse(m.toString()))),
  });
  cleanup.push(() => ws.close());
  const conn = once(server, "connection");
  await app.inject({
    method: "POST",
    url: "/api/networks",
    payload: {
      host: "127.0.0.1",
      port,
      nick: "Me",
      autoConnect: true,
      autoJoin: ["#news"],
      performCommands: ["/msg NickServ IDENTIFY topsecret"],
    },
  });
  const [peer] = await conn;
  cleanup.push(() => peer.destroy());
  let raw = "";
  peer.on("data", (d: Buffer) => (raw += d.toString()));
  await vi.waitFor(() => expect(raw).toContain("NICK Me"));
  // Pre-registration 451 should not trigger an error toast
  peer.write(":irc.local 451 * :You have not registered\r\n");
  peer.write(":irc.local 001 Me :Welcome\r\n");
  await vi.waitFor(() => expect(raw).toContain("PRIVMSG NickServ :IDENTIFY topsecret"));
  // Must NOT treat NickServ's "This nickname is registered and protected." warning as identified
  peer.write(":NickServ!s@irc.local NOTICE Me :This nickname is registered and protected. If it is your nick, type /msg NickServ IDENTIFY password.\r\n");
  await new Promise((r) => setTimeout(r, 80));
  expect(raw).not.toContain("JOIN #news");
  expect(events.some((e) => e.type === "error" && e.data.includes("You have not registered"))).toBe(false);
  // Once NickServ accepts the password, JOIN is flushed immediately
  peer.write(":NickServ!s@irc.local NOTICE Me :Password accepted - you are now recognized.\r\n");
  await vi.waitFor(() => expect(raw).toContain("JOIN #news"));
});

it("suppresses recovered alerts and publishes only the latest pending detail at the first deadline", async () => {
  const db = new DB((await temp()).configDir);
  cleanup.push(() => db.sql.close());
  vi.useFakeTimers();
  cleanup.push(() => vi.useRealTimers());
  const push = vi.fn();
  const alerts = new AlertManager(db, push);
  cleanup.push(() => alerts.close());
  const issue = {
    key: "conn:n", category: "connection" as const, networkId: "n",
    title: "Connection failed", message: "timeout", delayMs: 4000,
  };
  alerts.raise(issue);
  alerts.resolveMatching(a => a.networkId === "n", "Connected");
  alerts.raise({ ...issue, key: "chan:n:#test" });
  alerts.resolveByKey("chan:n:#test", "Joined #test");
  vi.advanceTimersByTime(5000);
  expect(db.alerts()).toEqual([]);
  expect(push).not.toHaveBeenCalled();

  alerts.raise(issue);
  vi.advanceTimersByTime(3000);
  alerts.raise({ ...issue, message: "closed" });
  vi.advanceTimersByTime(1000);
  expect(db.alerts()).toMatchObject([{ count: 1, message: "closed" }]);
  expect(push).toHaveBeenCalledWith("error", "Connection failed: closed");
  alerts.raise(issue);
  alerts.purge({ includeActive: true });
  vi.advanceTimersByTime(5000);
  expect(db.alerts()).toEqual([]);
  expect(push).toHaveBeenLastCalledWith("alerts_sync", []);
});

it("tracks IRC failures through recovery, acknowledgement, export and history cleanup", async () => {
  const opts = await temp();
  const { server, port } = await listen();
  const app = await buildServer({ ...opts, basePath: "", password: "" });
  cleanup.push(() => app.close());
  const post = (url: string, payload = {}) => app.inject({ method: "POST", url, payload });
  const networkId = (await post("/api/networks", { host: "127.0.0.1", port, nick: "Me" })).json().id;
  const list = async () => (await app.inject("/api/alerts")).json();
  const conn = once(server, "connection");
  await post(`/api/networks/${networkId}/connect`);
  const [peer] = await conn;
  cleanup.push(() => peer.destroy());
  await once(peer, "data");
  const send = (...lines: string[]) => peer.write(lines.join("\r\n") + "\r\n");
  send(":irc.local 464 Me :Password incorrect", ":irc.local 001 Me :Welcome",
    ":irc.local 475 Me #locked :Bad key", ":irc.local 475 Me #locked :Key needed",
    ":NickServ!service@irc NOTICE Me :Invalid password private-value");
  await vi.waitFor(async () => expect(await list()).toHaveLength(3));
  const rows = await list();
  expect(rows).toEqual(expect.arrayContaining([
    expect.objectContaining({ title: "Wrong server password", status: "resolved", resolutionNote: "Connected" }),
    expect.objectContaining({ title: "Cannot join channel", status: "active", count: 2, target: "#locked" }),
    expect.objectContaining({ title: "Wrong NickServ password", status: "active" }),
  ]));
  expect(JSON.stringify(rows)).not.toContain("private-value");
  send(":Me!u@host JOIN #Locked", ":NickServ!service@irc NOTICE Me :You are now identified",
    ":irc.local 473 Me #invite :Invite only", ":irc.local 471 Me #full :Channel full");
  await vi.waitFor(async () => expect(await list()).toHaveLength(5));
  const current = await list();
  expect(current).toEqual(expect.arrayContaining([
    expect.objectContaining({ status: "resolved", resolutionNote: "Joined #Locked" }),
    expect.objectContaining({ status: "resolved", resolutionNote: "Identified with NickServ" }),
  ]));
  const invite = current.find((a: { target: string }) => a.target === "#invite");
  await post(`/api/alerts/${invite.id}/ack`);
  expect((await list()).find((a: { id: string }) => a.id === invite.id).status).toBe("acknowledged");
  const report = await app.inject("/api/alerts/export");
  expect(report.headers["content-type"]).toMatch(/^text\/plain/);
  expect(report.headers["content-disposition"]).toContain("webircchat-alerts.txt");
  expect(report.body).toMatch(/CURRENT ALERTS[\s\S]*#full[\s\S]*HISTORY[\s\S]*Joined #Locked/);
  expect(report.body).not.toContain("private-value");

  const db = new DB(opts.configDir);
  cleanup.push(() => db.sql.close());
  db.sql.prepare("UPDATE alerts SET updatedAt=1, resolvedAt=1 WHERE id=?").run(invite.id);
  await post("/api/alerts/purge", { olderThanDays: 30 });
  expect(await list()).toHaveLength(4);
  await post("/api/alerts/purge", { olderThanDays: null });
  expect(await list()).toMatchObject([{ status: "active", target: "#full" }]);
  await post("/api/alerts/ack-all");
  expect(await list()).toMatchObject([{ status: "acknowledged" }]);
  send(":irc.local 471 Me #full :Still full");
  await vi.waitFor(async () => expect(await list()).toHaveLength(2));
  await post("/api/alerts/purge", { includeActive: true });
  expect(await list()).toEqual([]);
});

it("tracks announceUnread separately from human chat unread and resets both on read", async () => {
  const { network, register } = await sessionFixture(true);
  const { peer, app } = await register();
  const chanBuf = async () =>
    (await app.inject("/api/state")).json().states[0].buffers.find((b: { target: string }) => b.target === "#warez");
  peer.write(
    ":Me!u@h JOIN #warez\r\n" +
    ":Bot1!b@h PRIVMSG #warez :#12 1x [1.2G] Show.Me.S01E01.mkv\r\n" +
    ":Bot1!b@h PRIVMSG #warez :** BEAST **\r\n" +
    ":Bot1!b@h PRIVMSG #warez :** Welcome Me **\r\n" +
    ":Bot2!b@h PRIVMSG #warez :** Bandwidth Usage ** Current: 0.0KB/s\r\n" +
    ":Alice!a@h PRIVMSG #warez :hello everyone\r\n",
  );
  await vi.waitFor(async () => expect(await chanBuf()).toMatchObject({ unread: 5, announceUnread: 4, mentions: 0 }));
  await app.inject({ method: "POST", url: `/api/networks/${network.id}/read`, payload: { target: "#warez" } });
  expect(await chanBuf()).toMatchObject({ unread: 0, announceUnread: 0, mentions: 0 });
});

it("routes Global notices to *status, avoids red mentions on NOTICEs, and persists UI prefs in /config/ui.yml", async () => {
  const { file, start, register } = await sessionFixture(true);
  const { peer, app } = await register();
  peer.write(
    ":irc.local NOTICE Me :*** Found your hostname\r\n" +
    ":Global!services@irc NOTICE Me :[Logon News] Welcome to the network\r\n" +
    ":NickServ!services@irc NOTICE Me :Password accepted\r\n" +
    ":Friend!f@host PRIVMSG Me :hey are you around?\r\n",
  );
  const buffers = async () => (await app.inject("/api/state")).json().states[0].buffers;
  await vi.waitFor(async () =>
    expect(await buffers()).toEqual(
      expect.arrayContaining([expect.objectContaining({ target: "Friend", unread: 1, mentions: 1 })]),
    ),
  );
  const list = await buffers();
  expect(list.find((b: { target: string }) => b.target === "Global")).toBeUndefined();
  expect(list.find((b: { target: string }) => b.target === "*status")).toMatchObject({ unread: 0, mentions: 0 });
  expect(list.find((b: { target: string }) => b.target === "NickServ")).toMatchObject({ unread: 1, mentions: 0 });

  // Persist UI preferences (including timed mute and protected chat) to /config/ui.yml
  const future = Date.now() + 3_600_000;
  const expired = Date.now() - 10_000;
  const patched = await app.inject({
    method: "PATCH",
    url: "/api/ui-prefs",
    payload: {
      hideAnnounces: true,
      muted: {
        "n1/#spam": { until: future, preset: "1h" },
        "n1/#old": { until: expired, preset: "15m" },
      },
      keepUnread: ["n1/friend"],
    },
  });
  expect(patched.statusCode).toBe(200);
  expect(patched.json()).toMatchObject({
    hideAnnounces: true,
    muted: { "n1/#spam": { until: future, preset: "1h" } },
    keepUnread: ["n1/friend"],
  });
  expect(patched.json().muted["n1/#old"]).toBeUndefined();

  // Verify persistence across server restart via /config/ui.yml
  const uiFile = path.join(path.dirname(file), "ui.yml");
  expect(parse(await fs.readFile(uiFile, "utf8"))).toMatchObject({ hideAnnounces: true, keepUnread: ["n1/friend"] });
  await app.close();
  const restarted = await start();
  const nextState = (await restarted.inject("/api/state")).json();
  expect(nextState.uiPrefsInitialized).toBe(true);
  expect(nextState.uiPrefs).toMatchObject({
    hideAnnounces: true,
    muted: { "n1/#spam": { until: future, preset: "1h" } },
    keepUnread: ["n1/friend"],
  });
});

it("does not stay identified when NickServ requires email confirmation after registration", async () => {
  const { register } = await sessionFixture(true);
  const { peer, app } = await register();
  const identified = async () => (await app.inject("/api/state")).json().states[0].identified;
  peer.write(
    ":NickServ!services@irc NOTICE Me :Nickname Me registered.\r\n" +
    ":NickServ!services@irc NOTICE Me :Your email address is not confirmed. To confirm it, follow the instructions that were emailed to you.\r\n" +
    ":NickServ!services@irc NOTICE Me :Your account will expire, if not confirmed, in 1 day.\r\n",
  );
  await vi.waitFor(async () => {
    const msgs = (await app.inject(`/api/networks/${(await app.inject("/api/state")).json().networks[0].id}/messages?target=NickServ`)).json();
    expect(msgs.some((m: { text: string }) => m.text.includes("expire, if not confirmed"))).toBe(true);
  });
  expect(await identified()).toBe(false);

  peer.write(":NickServ!services@irc NOTICE Me :Your email address has been confirmed.\r\n");
  await vi.waitFor(async () => expect(await identified()).toBe(true));

  // Also handle Atheme order: activation instructions BEFORE "is now registered", then "has now been verified"
  peer.write(
    ":NickServ!services@irc NOTICE Me :An email containing nickname activation instructions has been sent to me@example.com.\r\n" +
    ":NickServ!services@irc NOTICE Me :If you do not complete registration within one day, your nickname will expire.\r\n" +
    ":NickServ!services@irc NOTICE Me :Me is now registered to me@example.com.\r\n",
  );
  await vi.waitFor(async () => expect(await identified()).toBe(false));
  peer.write(":NickServ!services@irc NOTICE Me :Me has now been verified.\r\n");
  await vi.waitFor(async () => expect(await identified()).toBe(true));
  // Passcode flow: passcode prompt -> user submits confirm -> "Nickname ... registered under your account:" flips identified=true
  peer.write(":NickServ!s@irc.local NOTICE Me :A passcode has been sent to me@example.com, please type /msg NickServ confirm <passcode> to complete registration\r\n");
  await vi.waitFor(async () =>
    expect((await app.inject("/api/state")).json().states[0].identified).toBe(false),
  );
  const netId = (await app.inject("/api/state")).json().networks[0].id;
  await app.inject({
    method: "POST",
    url: `/api/networks/${netId}/nickserv`,
    payload: { action: "verify", rawCommand: "/msg NickServ confirm 123456" },
  });
  peer.write(":NickServ!s@irc.local NOTICE Me :Nickname \x02Me\x02 registered under your account: *Me@*.example.net\r\n");
  await vi.waitFor(async () =>
    expect((await app.inject("/api/state")).json().states[0].identified).toBe(true),
  );
});

it("authenticates via SASL using Default NickServ credentials and skips redundant IDENTIFY", async () => {
  const opts = { ...(await temp()), basePath: "", password: "" };
  const { server, port } = await listen();
  const db = new DB(opts.configDir);
  db.updateSettings({ defaultNickServPassword: "my-ns-password" });
  const network = db.saveNetwork({
    host: "127.0.0.1",
    port,
    nick: "MyNick",
    saslEnabled: true,
    saslUseNickServ: true,
    performCommands: ["/msg NickServ IDENTIFY oldpass", "/mode MyNick +i"],
    autoConnect: true,
  });
  db.sql.close();

  const conn = once(server, "connection");
  const app = await buildServer(opts);
  cleanup.push(() => app.close());
  const [peer] = await conn;
  cleanup.push(() => peer.destroy());

  let raw = "";
  let sentCapAck = false;
  let sentAuthPlus = false;
  let sentLoggedIn = false;
  peer.on("data", (chunk: Buffer) => {
    raw += chunk.toString();
    if (!sentCapAck && raw.includes("CAP LS")) {
      sentCapAck = true;
      peer.write(":irc.local CAP * LS :sasl\r\n");
    }
    if (!sentAuthPlus && raw.includes("CAP REQ") && raw.includes("sasl")) {
      peer.write(":irc.local CAP * ACK :sasl\r\n");
    }
    if (!sentAuthPlus && raw.includes("AUTHENTICATE PLAIN")) {
      sentAuthPlus = true;
      peer.write("AUTHENTICATE +\r\n");
    }
    const expectedB64 = Buffer.from("MyNick\0MyNick\0my-ns-password").toString("base64");
    if (!sentLoggedIn && raw.includes(`AUTHENTICATE ${expectedB64}`)) {
      sentLoggedIn = true;
      peer.write(
        ":irc.local 900 MyNick MyNick!u@h MyNick :You are now logged in as MyNick\r\n" +
        ":irc.local 903 MyNick :SASL authentication successful\r\n" +
        ":irc.local 001 MyNick :Welcome\r\n",
      );
    }
  });

  await vi.waitFor(async () => {
    const st = (await app.inject("/api/state")).json().states[0];
    expect(st).toMatchObject({ status: "connected", identified: true });
  });
  await vi.waitFor(() => expect(raw).toContain("MODE MyNick +i"));
  expect(raw).not.toContain("PRIVMSG NickServ :IDENTIFY");
  expect((await app.inject(`/api/networks/${network.id}`)).json()).toMatchObject({
    saslEnabled: true,
    saslUseNickServ: true,
  });
});

it("pauses auto-reconnect on flood/Q-Line server disconnects and falls back to altNick on 432", async () => {
  const opts = { ...(await temp()), basePath: "", password: "" };
  const { server, port } = await listen();
  const db = new DB(opts.configDir);
  const network = db.saveNetwork({
    host: "127.0.0.1",
    port,
    nick: "wirc5189",
    altNick: "SafeNick",
    autoConnect: true,
  });
  db.sql.close();

  let connections = 0;
  const firstConn = once(server, "connection");
  server.on("connection", () => connections++);
  const app = await buildServer(opts);
  cleanup.push(() => app.close());
  const [peer] = await firstConn;
  cleanup.push(() => peer.destroy());

  let raw = "";
  let sent432 = false;
  let welcomed = false;
  peer.on("data", (chunk: Buffer) => {
    raw += chunk.toString();
    if (!sent432 && raw.includes("NICK wirc5189")) {
      sent432 = true;
      peer.write(":irc.local 432 * wirc5189 :Erroneous nickname\r\n");
    }
    if (!welcomed && raw.includes("NICK SafeNick")) {
      welcomed = true;
      peer.write(":irc.local 001 SafeNick :Welcome\r\n");
    }
  });

  // Normal 432 falls back to altNick (SafeNick) and registers cleanly
  await vi.waitFor(async () =>
    expect((await app.inject("/api/state")).json().states[0]).toMatchObject({ status: "connected", nick: "SafeNick" }),
  );

  // Channel ban (474) must NOT disconnect the server, and drops the banned channel from session.yml
  peer.write(":SafeNick!u@h JOIN :#banned\r\n");
  await vi.waitFor(async () =>
    expect(await fs.readFile(path.join(opts.configDir, "session.yml"), "utf8")).toContain("#banned"),
  );
  peer.write(":irc.local 474 SafeNick #banned :Cannot join channel (+b)\r\n");
  await vi.waitFor(async () =>
    expect(await fs.readFile(path.join(opts.configDir, "session.yml"), "utf8")).not.toContain("#banned"),
  );
  expect((await app.inject("/api/state")).json().states[0].status).toBe("connected");

  // Server Q-Line / flood Closing Link pauses auto-reconnect cleanly as disconnected AND marks connected: false in session.yml
  peer.write("ERROR :Closing Link: SafeNick[host] (services.irc.local (Q-Lined: [oper] flood))\r\n");
  peer.end();
  await vi.waitFor(async () =>
    expect((await app.inject("/api/state")).json().states[0].status).toBe("disconnected"),
  );
  const savedSession = await fs.readFile(path.join(opts.configDir, "session.yml"), "utf8");
  expect(savedSession).toContain("connected: false");
  const alerts = (await app.inject("/api/alerts")).json();
  expect(alerts).toEqual(
    expect.arrayContaining([
      expect.objectContaining({
        networkId: network.id,
        title: "Auto-reconnect paused (flood / ban)",
        status: "active",
      }),
    ]),
  );
  expect(connections).toBe(1);

  // A 432 ban/flood rejection must immediately pause auto-reconnect instead of evading via altNick
  const secondConn = once(server, "connection");
  await app.inject({ method: "POST", url: `/api/networks/${network.id}/connect` });
  const [peer2] = await secondConn;
  cleanup.push(() => peer2.destroy());
  let raw2 = "";
  let sentFlood432 = false;
  peer2.on("data", (chunk: Buffer) => {
    raw2 += chunk.toString();
    if (!sentFlood432 && raw2.includes("NICK wirc5189")) {
      sentFlood432 = true;
      peer2.write(":irc.local 432 * wirc5189 :Nickname is unavailable: [oper] flood\r\n");
    }
  });
  await vi.waitFor(async () =>
    expect((await app.inject("/api/state")).json().states[0].status).toBe("disconnected"),
  );
  expect(raw2).not.toContain("NICK SafeNick");
});

it("replies to CTCP VERSION with WebIRCChat 1.1 by default and honors configured presets", async () => {
  const opts = { ...(await temp()), basePath: "", password: "" };
  const { server, port } = await listen();
  const app = await buildServer(opts);
  cleanup.push(() => app.close());

  expect((await app.inject("/api/state")).json().settings.ctcpVersion).toBe("WebIRCChat 1.1");
  await app.inject({
    method: "PATCH",
    url: "/api/settings",
    payload: { ctcpVersion: "HexChat 2.16.1" },
  });

  const conn = once(server, "connection");
  await app.inject({
    method: "POST",
    url: "/api/networks",
    payload: { host: "127.0.0.1", port, nick: "Me", autoConnect: true },
  });
  const [peer] = await conn;
  cleanup.push(() => peer.destroy());
  let raw = "";
  let welcomed = false;
  peer.on("data", (chunk: Buffer) => {
    raw += chunk.toString();
    if (!welcomed && raw.includes("NICK Me")) {
      welcomed = true;
      peer.write(":irc.local 001 Me :Welcome\r\n");
      peer.write(":TVguard!bot@irc.local PRIVMSG Me :\x01VERSION\x01\r\n");
    }
  });
  await vi.waitFor(() =>
    expect(raw).toContain("NOTICE TVguard :\x01VERSION HexChat 2.16.1\x01"),
  );
});

it("reports internal, external, and reverse-proxy authentication status via /api/config", async () => {
  const baseOpts = await temp();
  const app = await buildServer({ ...baseOpts, basePath: "", password: "", externalAuth: "Authelia" });
  cleanup.push(() => app.close());
  expect((await app.inject("/api/config")).json()).toMatchObject({ authEnabled: false, externalAuth: "Authelia" });

  const app2 = await buildServer({ ...(await temp()), basePath: "", password: "", externalAuth: "" });
  cleanup.push(() => app2.close());
  expect((await app2.inject("/api/config")).json()).toMatchObject({ authEnabled: false, externalAuth: "" });
  expect(
    (await app2.inject({ url: "/api/config", headers: { "remote-user": "pat" } })).json(),
  ).toMatchObject({ authEnabled: false, externalAuth: "Reverse proxy" });

  const app3 = await buildServer({ ...(await temp()), basePath: "", username: "pat", password: "secret", externalAuth: "" });
  cleanup.push(() => app3.close());
  const unauth = await app3.inject("/api/state");
  expect(unauth.statusCode).toBe(401);
  expect(unauth.json()).toMatchObject({ usernameRequired: true });
  // Password alone or wrong username is rejected
  expect((await app3.inject({ url: "/api/state", headers: { authorization: "Bearer secret" } })).statusCode).toBe(401);
  expect((await app3.inject({ url: "/api/state", headers: { authorization: "Bearer other:secret" } })).statusCode).toBe(401);
  // Correct username + password succeeds via Bearer and Basic
  expect((await app3.inject({ url: "/api/state", headers: { authorization: "Bearer pat:secret" } })).statusCode).toBe(200);
  const basic = Buffer.from("pat:secret").toString("base64");
  const cfgRes = await app3.inject({ url: "/api/config", headers: { authorization: `Basic ${basic}` } });
  expect(cfgRes.statusCode).toBe(200);
  expect(cfgRes.json()).toMatchObject({ authEnabled: true, authUsernameEnabled: true });
});

it("factory resets networks, alerts, ui.yml, and session.yml via POST /api/reset", async () => {
  const { file, register } = await sessionFixture(true);
  const { app } = await register();
  const dir = path.dirname(file);
  await app.inject({ method: "PATCH", url: "/api/ui-prefs", payload: { onboardingDismissed: true, hideAnnounces: true } });
  await app.inject({ method: "PATCH", url: "/api/settings", payload: { defaultNick: "pat" } });
  expect((await app.inject("/api/state")).json().networks).toHaveLength(1);
  expect(await fs.stat(path.join(dir, "ui.yml"))).toBeTruthy();

  const { configPath, manualPath } = await loadPresets(dir);
  const edited = "presets: [{name: Keep, host: keep.example}]";
  await fs.writeFile(configPath, edited);
  await fs.writeFile(manualPath, "includeDefaults: false\npresets: []");
  const res = await app.inject({ method: "POST", url: "/api/reset" });
  await expect(fs.stat(manualPath)).rejects.toMatchObject({ code: "ENOENT" });
  expect(await fs.readFile(configPath, "utf8")).toBe(edited);
  expect((await app.inject("/api/presets")).json()).toEqual({
    configPath, manualPath, includeDefaults: true, presets: [expect.objectContaining({ name: "Keep" })],
  });
  expect(res.statusCode).toBe(200);
  const after = (await app.inject("/api/state")).json();
  expect(after.networks).toEqual([]);
  expect(after.alerts).toEqual([]);
  expect(after.transfers).toEqual([]);
  expect(after.settings.defaultNick).toBe("");
  expect(after.uiPrefs.onboardingDismissed).toBe(false);
  expect(after.uiPrefsInitialized).toBe(false);
  await expect(fs.stat(path.join(dir, "ui.yml"))).rejects.toThrow();
  await expect(fs.stat(path.join(dir, "session.yml"))).rejects.toThrow();
});

it("seeds missing defaults on reset without recreating manual presets", async () => {
  const opts = await temp();
  const app = await buildServer({ ...opts, password: "" });
  cleanup.push(() => app.close());
  const { configPath, manualPath } = await loadPresets(opts.configDir);
  await fs.unlink(manualPath);
  await fs.unlink(configPath);
  expect((await app.inject({ method: "POST", url: "/api/reset" })).statusCode).toBe(200);
  expect(parse(await fs.readFile(configPath, "utf8")).presets).toHaveLength(15);
  await expect(fs.stat(manualPath)).rejects.toMatchObject({ code: "ENOENT" });
});

it("auto-extracts archives safely, rejects path traversal, and optionally deletes source archive", async () => {
  expect(isSupportedArchive("release.tar")).toBe(true);
  expect(isSupportedArchive("release.tar.gz")).toBe(true);
  expect(isSupportedArchive("release.7z")).toBe(true);
  expect(isSupportedArchive("release.part01.rar")).toBe(true);
  expect(isSupportedArchive("release.part02.rar")).toBe(false);
  expect(isSupportedArchive("movie.mkv")).toBe(false);
  expect(() => validateEntries(["../evil.txt"])).toThrow(/Unsafe archive path/);
  expect(() => validateEntries(["/etc/passwd"])).toThrow(/Unsafe archive path/);

  const dirs = await temp();
  await fs.mkdir(dirs.downloadDir, { recursive: true });
  const srcDir = path.join(dirs.configDir, "src");
  await fs.mkdir(srcDir, { recursive: true });
  await fs.writeFile(path.join(srcDir, "hello.txt"), "hello world");
  await fs.writeFile(path.join(srcDir, "readme.nfo"), "info");
  const tarPath = path.join(dirs.downloadDir, "My.Pack.tar");
  execFileSync("tar", ["-cf", tarPath, "-C", srcDir, "hello.txt", "readme.nfo"]);

  // Extract staging inside incompleteDir, keeping source archive
  const kept = await extractArchive(tarPath, dirs.downloadDir, {
    deleteSource: false,
    stagingDir: dirs.incompleteDir,
  });
  expect(kept.isDirectory).toBe(true);
  expect(kept.sourceDeleted).toBe(false);
  expect(await fs.readFile(path.join(kept.outputPath, "hello.txt"), "utf8")).toBe("hello world");
  expect(await fs.stat(tarPath)).toBeTruthy();

  // Password file parsing (including passwords starting with #) & API round-trip
  expect(parseExtractPasswords("#change_me\n\n#www.example.org\npass2\n#change_me\n")).toEqual([
    "#change_me",
    "#www.example.org",
    "pass2",
  ]);
  const savedPw = saveExtractPasswordsFile(dirs.configDir, "wrongpw\n#my-secret-pw\n");
  expect(savedPw.count).toBe(2);

  // End-to-end auto-extract + delete source on DCC transfer completion (staged in incompleteDir!)
  const tarBytes = await fs.readFile(tarPath);
  await fs.rm(tarPath, { force: true });
  await fs.rm(kept.outputPath, { recursive: true, force: true });

  const db = new DB(dirs.configDir);
  cleanup.push(() => db.sql.close());
  db.updateSettings({ autoExtract: true, deleteArchiveAfterExtract: true });
  const { id } = db.saveNetwork({ host: "localhost" });
  const dcc = new DccManager(dirs);
  const irc = {
    ready: () => true,
    say: vi.fn(),
    connect: vi.fn(),
    join: vi.fn(),
    ctcp: vi.fn(),
  };
  const q = new XdccQueueManager(db, irc, () => {}, dcc, dirs.configDir, 0);
  cleanup.push(() => q.close());

  const { server, port } = await listen();
  const conn = once(server, "connection");
  const transfer = q.enqueue(id, "#chan", "Bot", 1);
  q.handleDcc(id, "Bot", `DCC SEND Show.S01E01.tar 2130706433 ${port} ${tarBytes.length}`);
  const [sock] = await conn;
  sock.end(tarBytes);

  await vi.waitFor(() => {
    expect(transfer.status).toBe("completed");
    expect(transfer.statusMessage).toContain("source deleted");
  });
  // Source .tar was deleted from incompleteDir and NEVER left in downloadDir; extracted folder exists in downloadDir
  await expect(fs.stat(path.join(dirs.incompleteDir, "Show.S01E01.tar"))).rejects.toThrow();
  await expect(fs.stat(path.join(dirs.downloadDir, "Show.S01E01.tar"))).rejects.toThrow();
  expect(await fs.readFile(path.join(dirs.downloadDir, "Show.S01E01", "hello.txt"), "utf8")).toBe("hello world");

  // Corrupt archive: moves intact source archive from incompleteDir to downloadDir, finishes completed, raises alert
  const badBytes = Buffer.from("not a real tar archive");
  const conn2 = once(server, "connection");
  const badTransfer = q.enqueue(id, "#chan", "Bot", 2);
  q.handleDcc(id, "Bot", `DCC SEND Broken.tar 2130706433 ${port} ${badBytes.length}`);
  const [sock2] = await conn2;
  sock2.end(badBytes);

  await vi.waitFor(() => {
    expect(badTransfer.status).toBe("completed");
    expect(badTransfer.statusMessage).toContain("extraction failed");
  });
  expect(await fs.stat(path.join(dirs.downloadDir, "Broken.tar"))).toBeTruthy();
  expect(db.alerts().some((a) => a.title === "Archive extraction failed")).toBe(true);

  // Password-protected API endpoint check
  const app = await buildServer({ ...(await temp()), basePath: "", password: "" });
  cleanup.push(() => app.close());
  const getPw = await app.inject("/api/extract-passwords");
  expect(getPw.statusCode).toBe(200);
  expect(getPw.json().count).toBe(0);
  const putPw = await app.inject({
    method: "PUT",
    url: "/api/extract-passwords",
    payload: { content: "#secret1\nsecret2" },
  });
  expect(putPw.statusCode).toBe(200);
  expect(putPw.json().count).toBe(2);
});

it("turns /list connection-warmup cooldowns into a channel_list timer instead of an error alert", async () => {
  expect(parseWaitDurationSeconds("You must have been using this nick for at least 30 seconds to register.")).toEqual({
    seconds: 30,
    kind: "nick",
  });
  expect(parseWaitDurationSeconds("You must be connected for at least 60 seconds before you can use this command")).toEqual({
    seconds: 60,
    kind: "connect",
  });

  const opts = { ...(await temp()), basePath: "", password: "" };
  const { server, port } = await listen();
  const app = await buildServer(opts);
  cleanup.push(() => app.close());

  const events: ServerEvent[] = [];
  const ws = await app.injectWS("/ws", {}, {
    onInit: (socket) => socket.on("message", (m) => events.push(JSON.parse(m.toString()))),
  });
  cleanup.push(() => ws.close());

  const conn = once(server, "connection");
  const net = (
    await app.inject({
      method: "POST",
      url: "/api/networks",
      payload: { host: "127.0.0.1", port, nick: "Me", autoConnect: true },
    })
  ).json();
  const [peer] = await conn;
  cleanup.push(() => peer.destroy());

  let raw = "";
  let welcomed = false;
  let replied = false;
  peer.on("data", (chunk: Buffer) => {
    raw += chunk.toString();
    if (!welcomed && raw.includes("NICK Me")) {
      welcomed = true;
      peer.write(":irc.local 001 Me :Welcome\r\n");
    }
    if (!replied && raw.includes("LIST")) {
      replied = true;
      peer.write(":irc.local 481 Me :You must be connected for at least 60 seconds before you can use this command\r\n");
    }
  });

  await vi.waitFor(async () =>
    expect((await app.inject("/api/state")).json().states[0]).toMatchObject({ status: "connected" }),
  );
  await app.inject({
    method: "POST",
    url: `/api/networks/${net.id}/send`,
    payload: { target: "*status", text: "/list" },
  });

  await vi.waitFor(() =>
    expect(events).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          type: "channel_list",
          data: expect.objectContaining({
            networkId: net.id,
            status: "cooldown",
          }),
        }),
      ]),
    ),
  );
  expect((await app.inject("/api/alerts")).json()).toEqual([]);
});

it("auto-closes the XDCC bot PM after transfer completion and ignores trailing completion notices", async () => {
  const opts = { ...(await temp()), basePath: "", password: "" };
  const { server, port } = await listen();
  const app = await buildServer(opts);
  cleanup.push(() => app.close());

  const conn = once(server, "connection");
  const net = (
    await app.inject({
      method: "POST",
      url: "/api/networks",
      payload: { host: "127.0.0.1", port, nick: "Me", autoConnect: true },
    })
  ).json();
  const [peer] = await conn;
  cleanup.push(() => peer.destroy());

  const dccSrv = await listen();
  let raw = "";
  let welcomed = false;
  let offered = false;
  peer.on("data", (chunk: Buffer) => {
    raw += chunk.toString();
    if (!welcomed && raw.includes("NICK Me")) {
      welcomed = true;
      peer.write(":irc.local 001 Me :Welcome\r\n");
    }
    if (!offered && raw.includes("PRIVMSG SakuraServ :xdcc send #1")) {
      offered = true;
      peer.write(":SakuraServ!bot@irc.local NOTICE Me :** Sending you pack #1\r\n");
      peer.write(`:SakuraServ!bot@irc.local PRIVMSG Me :\x01DCC SEND episode.mkv 2130706433 ${dccSrv.port} 5\x01\r\n`);
    }
  });

  await vi.waitFor(async () =>
    expect((await app.inject("/api/state")).json().states[0].status).toBe("connected"),
  );
  const dccConn = once(dccSrv.server, "connection");
  await app.inject({
    method: "POST",
    url: "/api/xdcc/transfers",
    payload: { networkId: net.id, bot: "SakuraServ", packNumber: 1 },
  });
  const [dccSock] = await dccConn;
  // Bot PM buffer exists while downloading
  await vi.waitFor(async () =>
    expect((await app.inject("/api/state")).json().states[0].buffers.some((b: { target: string }) => b.target === "SakuraServ")).toBe(true),
  );
  dccSock.end(Buffer.from("hello"));

  // Once transfer finishes, SakuraServ PM auto-closes from buffers
  await vi.waitFor(async () => {
    const st = (await app.inject("/api/state")).json();
    expect(st.transfers[0].status).toBe("completed");
    expect(st.states[0].buffers.some((b: { target: string }) => b.target === "SakuraServ")).toBe(false);
  });

  // Trailing "** Transfer Completed" notice shortly afterward must NOT reopen the closed bot PM
  peer.write(":SakuraServ!bot@irc.local NOTICE Me :** Transfer Completed (5 bytes)\r\n");
  await new Promise((r) => setTimeout(r, 80));
  expect(
    (await app.inject("/api/state")).json().states[0].buffers.some((b: { target: string }) => b.target === "SakuraServ"),
  ).toBe(false);
});

it("populates queued transfer filename and estimated size immediately from Search or indexed packs", async () => {
  const opts = { ...(await temp()), basePath: "", password: "" };
  const app = await buildServer(opts);
  cleanup.push(() => app.close());

  const net = (
    await app.inject({
      method: "POST",
      url: "/api/networks",
      payload: { host: "irc.example.net", port: 6697, tls: true, autoConnect: false },
    })
  ).json();

  // Explicit filename passed from Search / Chat
  const t1 = (
    await app.inject({
      method: "POST",
      url: "/api/xdcc/import",
      payload: {
        text: "xdcc send #1461",
        networkId: net.id,
        channel: "#ANNOUNCE",
        bot: "BEAST-X-DELTA",
        filename: "I.Robot.2004.German.1080p.mkv",
      },
    })
  ).json()[0];
  expect(t1.filename).toBe("I.Robot.2004.German.1080p.mkv");

  // Automatic fallback to SQLite channel_packs index (even for Smart Paste without filename)
  const db = new DB(opts.configDir);
  cleanup.push(() => db.sql.close());
  db.message({
    networkId: net.id,
    target: "#ANNOUNCE",
    type: "privmsg",
    fromNick: "BEAST-X-STYLES",
    text: "#236  1x [696M] Special.2026.mkv",
    isMention: false,
    detectedPacks: [{ bot: "BEAST-X-STYLES", packNumber: 236, size: "696M", filename: "Special.2026.mkv" }],
    timestamp: Date.now(),
  });
  const t2 = (
    await app.inject({
      method: "POST",
      url: "/api/xdcc/transfers",
      payload: { networkId: net.id, channel: "#ANNOUNCE", bot: "BEAST-X-STYLES", packNumber: 236 },
    })
  ).json();
  expect(t2.filename).toBe("Special.2026.mkv");
  expect(t2.totalBytes).toBe(Math.round(696 * 1024 * 1024));
});
