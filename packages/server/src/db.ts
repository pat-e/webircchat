import Database from "better-sqlite3";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { randomUUID } from "node:crypto";
import { nickServCredential } from "@webircchat/shared";
import type {
  Alert,
  Network,
  Transfer,
  Message,
  Settings,
  PublicSettings,
  SearchResult,
} from "@webircchat/shared";
import { config, networkSchema, randomWirc, settingsSchema } from "./config";
const json = ["autoJoin", "performCommands", "detectedPacks"],
  bool = ["tls", "rejectUnauthorized", "autoConnect", "isMention", "autoResume", "saslEnabled", "saslUseNickServ"];
function decode<T>(row: any): T {
  for (const k of json) if (k in row) row[k] = JSON.parse(row[k]);
  for (const k of bool) if (k in row) row[k] = !!row[k];
  return row;
}
export function redactSettings({ defaultNickServPassword, ...safe }: Settings): PublicSettings {
  return { ...safe, hasDefaultNickServPassword: Boolean(defaultNickServPassword) };
}
export function maskNickServCommand(text: string) {
  const match = nickServCredential.exec(text);
  if (!match) return text;
  const email = /^register$/i.test(match[1]) && /^\S+\s+(\S+@\S+)$/.exec(text.slice(match[0].length))?.[1];
  return `${match[1]} ********${email ? " " + email : ""}`;
}
const nickServReplySecret =
  /(\b(?:with(?:\s+the)?\s+password|your\s+password\s+is|password\s+(?:is|has\s+been\s+(?:set|changed)\s+to|was\s+set\s+to)|pass(?:word)?\s*[:=])\s*(?:[\x02\x1f\x1d\x1e\x16\x0f]|\x03\d{0,2}(?:,\d{1,2})?)*)([^\s\x02\x1f\x1d\x1e\x16\x0f]+)/gi;
export function maskNickServReply(text: string, secrets: string[] = []) {
  let out = text.replace(nickServReplySecret, (_, prefix: string, token: string) => {
    const punct = /[.,;!?]+$/.exec(token)?.[0] ?? "";
    const core = punct ? token.slice(0, -punct.length) : token;
    return core ? `${prefix}********${punct}` : `${prefix}${token}`;
  });
  for (const s of secrets) {
    if (s && s.length >= 4) out = out.replaceAll(s, "********");
  }
  return out;
}
export class DB {
  sql: Database.Database;
  settings: Settings;
  private readonly statements = new Map<string, Database.Statement>();
  private readonly sincePrune = new Map<string, number>();
  private readonly insertMessage: (
    m: Omit<Message, "id">,
    prune: boolean,
  ) => number;

  private statement(sql: string) {
    let stmt = this.statements.get(sql);
    if (!stmt) {
      stmt = this.sql.prepare(sql);
      this.statements.set(sql, stmt);
    }
    return stmt;
  }

  constructor(dir = config.configDir) {
    mkdirSync(dir, { recursive: true });
    this.sql = new Database(join(dir, "webircchat.db"));
    this.sql.pragma("journal_mode = WAL");
    this.sql.exec(`
 PRAGMA synchronous = NORMAL;
 PRAGMA temp_store = MEMORY;
 PRAGMA cache_size = -16000;
 PRAGMA busy_timeout = 5000;
 CREATE TABLE IF NOT EXISTS alerts(id TEXT PRIMARY KEY,key TEXT,category TEXT,networkId TEXT,networkName TEXT,target TEXT,title TEXT,message TEXT,status TEXT,resolutionNote TEXT,count INTEGER,createdAt INTEGER,updatedAt INTEGER,resolvedAt INTEGER);
 CREATE TABLE IF NOT EXISTS networks(id TEXT PRIMARY KEY,name,host,port INTEGER,tls,rejectUnauthorized,nick,altNick,username,realname,password,saslEnabled INTEGER DEFAULT 0,saslUseNickServ INTEGER DEFAULT 0,saslUsername,saslPassword,autoJoin,performCommands,autoConnect,createdAt);
 CREATE TABLE IF NOT EXISTS messages(id INTEGER PRIMARY KEY AUTOINCREMENT,networkId REFERENCES networks ON DELETE CASCADE,target TEXT COLLATE NOCASE,type,fromNick,text,timestamp,isMention,detectedPacks);
 CREATE INDEX IF NOT EXISTS history ON messages(networkId,target,id);
 CREATE TABLE IF NOT EXISTS xdcc_transfers(id TEXT PRIMARY KEY,networkId REFERENCES networks ON DELETE CASCADE,channel,bot,packNumber,filename,totalBytes,receivedBytes,status,mode,queuePosition,statusMessage,error,localPath,incompletePath,speedBps,etaSeconds,retries,createdAt,updatedAt,completedAt,autoResume INTEGER DEFAULT 0);
 CREATE TABLE IF NOT EXISTS channel_packs(id INTEGER PRIMARY KEY,networkId REFERENCES networks ON DELETE CASCADE,channel,bot TEXT COLLATE NOCASE,packNumber,filename,sizeText,sizeBytes,updatedAt,UNIQUE(networkId,bot,packNumber));
 CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY,value TEXT);`);
    if (!this.sql.prepare("SELECT 1 FROM pragma_table_info('xdcc_transfers') WHERE name='autoResume'").get())
      this.sql.exec("ALTER TABLE xdcc_transfers ADD COLUMN autoResume INTEGER DEFAULT 0");
    if (!this.sql.prepare("SELECT 1 FROM pragma_table_info('networks') WHERE name='saslEnabled'").get()) {
      this.sql.exec("ALTER TABLE networks ADD COLUMN saslEnabled INTEGER DEFAULT 0");
      this.sql.exec("UPDATE networks SET saslEnabled=1 WHERE COALESCE(saslUsername,'') != ''");
    }
    if (!this.sql.prepare("SELECT 1 FROM pragma_table_info('networks') WHERE name='saslUseNickServ'").get())
      this.sql.exec("ALTER TABLE networks ADD COLUMN saslUseNickServ INTEGER DEFAULT 0");
    this.insertMessage = this.sql.transaction(this.writeMessage.bind(this));
    const saved = Object.fromEntries(
      (this.sql.prepare("SELECT * FROM settings").all() as any[]).map((r) => [
        r.key,
        JSON.parse(r.value),
      ]),
    );
    this.settings = settingsSchema.parse({ ...saved, debugShowPasswords: false });
    if (saved.debugShowPasswords) {
      this.statement("INSERT OR REPLACE INTO settings VALUES(?,?)")
        .run("debugShowPasswords", "false");
    }
    if (!this.settings.defaultUsername) {
      this.settings.defaultUsername = randomWirc();
      this.statement("INSERT OR REPLACE INTO settings VALUES(?,?)")
        .run("defaultUsername", JSON.stringify(this.settings.defaultUsername));
    }
  }
  updateSettings(input: unknown) {
    const { hasDefaultNickServPassword, defaultNickServPassword = this.settings.defaultNickServPassword, ...patch } =
      input as Partial<Settings & PublicSettings>;
    const s = settingsSchema.parse({ ...this.settings, ...patch, defaultNickServPassword });
    this.sql.transaction(() => {
      for (const [k, v] of Object.entries(s))
        this.statement("INSERT OR REPLACE INTO settings VALUES(?,?)")
          .run(k, JSON.stringify(v));
    })();
    return (this.settings = s);
  }
  private save(table: "networks" | "xdcc_transfers", row: object) {
    const keys = Object.keys(row);
    // Restored and newly created transfers can have different property orders.
    const key = table + ":" + keys.join(",");
    let stmt = this.statements.get(key);
    if (!stmt) {
      stmt = this.sql.prepare(
        `INSERT INTO ${table} (${keys}) VALUES (${keys.map(() => "?")}) ON CONFLICT(id) DO UPDATE SET ${keys.map((k) => k + "=excluded." + k)}`,
      );
      this.statements.set(key, stmt);
    }
    return stmt.run(
      ...Object.values(row).map((v) =>
        typeof v === "boolean" ? +v : Array.isArray(v) ? JSON.stringify(v) : v,
      ),
    );
  }
  networks() {
    return this.statement("SELECT * FROM networks")
      .all()
      .map(decode<Network>);
  }
  network(id: string) {
    const n = this.statement("SELECT * FROM networks WHERE id=?").get(id);
    if (!n) throw Error("Unknown network");
    return decode<Network>(n);
  }
  saveNetwork(input: unknown, id?: string) {
    const old = id ? this.network(id) : undefined;
    const defaults = old
      ? {}
      : {
          ...(this.settings.defaultNick ? { nick: this.settings.defaultNick } : {}),
          ...(this.settings.defaultAltNick ? { altNick: this.settings.defaultAltNick } : {}),
          ...(this.settings.defaultUsername ? { username: this.settings.defaultUsername } : {}),
          ...(this.settings.defaultRealname ? { realname: this.settings.defaultRealname } : {}),
        };
    const n = networkSchema.parse({
      port: (input as any)?.tls ? 6697 : 6667,
      ...defaults,
      ...old,
      ...(input as object),
    });
    const row = {
      ...n,
      name: n.name || n.host,
      id: id || randomUUID(),
      createdAt: old?.createdAt ?? Date.now(),
    };
    this.save("networks", row);
    return row;
  }
  transfers() {
    return this.statement(
      "SELECT * FROM xdcc_transfers ORDER BY createdAt,rowid",
    )
      .all()
      .map(decode<Transfer>);
  }
  saveTransfer(t: Transfer) {
    this.save("xdcc_transfers", t);
  }
  nickServSecrets(networkId: string): string[] {
    const out: string[] = [];
    if (this.settings.defaultNickServPassword) out.push(this.settings.defaultNickServPassword);
    try {
      for (const cmd of this.network(networkId).performCommands) {
        const m = /^\/?msg\s+nickserv\s+identify\s+(\S+)/i.exec(cmd.trim());
        if (m?.[1]) out.push(m[1]);
      }
    } catch {}
    return out;
  }
  history(
    id: string,
    target: string,
    before = Number.MAX_SAFE_INTEGER,
    limit = 100,
  ) {
    const secrets =
      target.toLowerCase() === "nickserv" ? this.nickServSecrets(id) : [];
    return this.statement(
      "SELECT * FROM messages WHERE networkId=? AND target=? AND id<? ORDER BY id DESC LIMIT ?",
    )
      .all(id, target, before, limit)
      .map((row) => {
        const m = decode<Message>(row);
        if (m.target.toLowerCase() === "nickserv") {
          m.text =
            m.fromNick.toLowerCase() === "nickserv"
              ? maskNickServReply(m.text, secrets)
              : maskNickServCommand(m.text);
        }
        return m;
      })
      .reverse();
  }
  message(m: Omit<Message, "id">) {
    const key = m.networkId + "\n" + m.target.toLowerCase();
    const previous = this.sincePrune.get(key);
    const count = (previous ?? 0) + 1;
    const prune =
      config.history < 100 || previous === undefined || count >= 100;
    const id = this.insertMessage(m, prune);
    // Advance only after commit. Prune on the first insert after restart too,
    // so short sessions cannot accumulate unbounded excess history.
    this.sincePrune.set(key, count % 100);
    return { ...m, id };
  }
  private writeMessage(m: Omit<Message, "id">, prune: boolean) {
    const result = this.statement(
      "INSERT INTO messages(networkId,target,type,fromNick,text,timestamp,isMention,detectedPacks) VALUES(?,?,?,?,?,?,?,?)",
    ).run(
      m.networkId,
      m.target,
      m.type,
      m.fromNick,
      m.text,
      m.timestamp,
      +m.isMention,
      m.detectedPacks.length ? JSON.stringify(m.detectedPacks) : "[]",
    );
    if (prune)
      this.statement(
        "DELETE FROM messages WHERE networkId=? AND target=? AND id <= (SELECT id FROM messages WHERE networkId=? AND target=? ORDER BY id DESC LIMIT 1 OFFSET ?)",
      ).run(m.networkId, m.target, m.networkId, m.target, config.history);
    for (const p of m.detectedPacks)
      if (p.filename) {
        const size = p.size?.match(/^([\d.]+)\s*([KMGT]?)/i);
        this.statement(
          "INSERT INTO channel_packs(networkId,channel,bot,packNumber,filename,sizeText,sizeBytes,updatedAt) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(networkId,bot,packNumber) DO UPDATE SET channel=excluded.channel,filename=excluded.filename,sizeText=excluded.sizeText,sizeBytes=excluded.sizeBytes,updatedAt=excluded.updatedAt",
        ).run(
          m.networkId,
          m.target,
          p.bot,
          p.packNumber,
          p.filename,
          p.size ?? null,
          size
            ? Math.round(
                +size[1] *
                  1024 ** (" KMGT".indexOf(size[2].toUpperCase()) || 0),
              )
            : null,
          m.timestamp,
        );
      }
    return Number(result.lastInsertRowid);
  }
  alerts() {
    return this.statement(
      "SELECT * FROM alerts ORDER BY updatedAt DESC, rowid DESC",
    ).all() as Alert[];
  }
  activeAlerts() {
    return this.statement(
      "SELECT * FROM alerts WHERE status='active'",
    ).all() as Alert[];
  }
  saveAlert(alert: Alert) {
    this.statement(
      `INSERT OR REPLACE INTO alerts VALUES
      (@id,@key,@category,@networkId,@networkName,@target,@title,@message,@status,@resolutionNote,@count,@createdAt,@updatedAt,@resolvedAt)`,
    ).run(alert);
  }
  deleteAlerts(ids: string[]) {
    const remove = this.statement("DELETE FROM alerts WHERE id=?");
    this.sql.transaction(() => {
      for (const id of ids) remove.run(id);
    })();
  }
  pruneAlerts() {
    return this.statement(
      "DELETE FROM alerts WHERE rowid IN (SELECT rowid FROM alerts ORDER BY updatedAt DESC, rowid DESC LIMIT -1 OFFSET 500)",
    ).run().changes;
  }
  search(q: string) {
    const terms = [...new Set(q.trim().split(/\s+/).filter(Boolean))].slice(0, 20);
    const match = String.raw`(filename LIKE ? ESCAPE '\' OR bot LIKE ? ESCAPE '\' OR channel LIKE ? ESCAPE '\')`;
    const where = terms.length ? "WHERE " + terms.map(() => match).join(" AND ") : "";
    const params = terms.flatMap((term) => {
      const pattern = "%" + term.replace(/[\\%_]/g, "\\$&") + "%";
      return [pattern, pattern, pattern];
    });
    return this.sql
      .prepare(
        `SELECT 'local' source,host,networkId,channel,bot,packNumber,filename,sizeText size,sizeBytes
         FROM channel_packs JOIN networks ON networks.id=networkId
         ${where} ORDER BY updatedAt DESC LIMIT 500`,
      )
      .all(...params) as SearchResult[];
  }
  packCount(): number {
    const row = this.statement(
      "SELECT COUNT(*) as n FROM channel_packs",
    ).get() as { n: number };
    return row?.n ?? 0;
  }
  packInfo(
    networkId: string,
    bot: string,
    packNumber: number,
  ): { filename: string; sizeBytes: number | null } | undefined {
    return this.statement(
      "SELECT filename, sizeBytes FROM channel_packs WHERE networkId=? AND bot=? AND packNumber=?",
    ).get(networkId, bot, packNumber) as
      { filename: string; sizeBytes: number | null } | undefined;
  }
  channelBots(networkId: string, channel: string): string[] {
    return (
      this.statement(
        "SELECT DISTINCT bot FROM channel_packs WHERE networkId=? AND lower(channel)=lower(?)",
      ).all(networkId, channel) as { bot: string }[]
    ).map((r) => r.bot);
  }
  pruneBotPacks(networkId: string, bot: string, channel?: string) {
    if (channel) {
      this.statement(
        "DELETE FROM channel_packs WHERE networkId=? AND lower(channel)=lower(?) AND bot=?",
      ).run(networkId, channel, bot);
    } else {
      this.statement(
        "DELETE FROM channel_packs WHERE networkId=? AND bot=?",
      ).run(networkId, bot);
    }
  }
  reset() {
    this.sql.transaction(() => {
      this.sql.exec(`
        DELETE FROM alerts;
        DELETE FROM messages;
        DELETE FROM channel_packs;
        DELETE FROM xdcc_transfers;
        DELETE FROM networks;
        DELETE FROM settings;
      `);
      this.settings = settingsSchema.parse({ defaultUsername: randomWirc() });
      this.statement("INSERT OR REPLACE INTO settings VALUES(?,?)").run(
        "defaultUsername",
        JSON.stringify(this.settings.defaultUsername),
      );
    })();
    this.sincePrune.clear();
  }
}
