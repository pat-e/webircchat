import { resolve } from "node:path";
import { z } from "zod";
import { DEFAULT_CTCP_VERSION } from "@webircchat/shared";
const e = process.env;
const dir = (key: string, path: string) =>
  resolve(e[key] || (e.NODE_ENV === "production" ? "/" : "./data/") + path);
const port = z.coerce.number().int().min(1).max(65535);
export const config = {
  port: port.parse(e.PORT || 9000),
  host: e.HOST || "0.0.0.0",
  basePath: ("/" + (e.BASE_PATH || ""))
    .replace(/^\/+/, "/")
    .replace(/\/+$/, ""),
  username: (e.AUTH_USERNAME || "").trim(),
  password: e.AUTH_PASSWORD || "",
  externalAuth: (e.EXTERNAL_AUTH || "").trim(),
  configDir: dir("CONFIG_DIR", "config"),
  downloadDir: dir("DOWNLOAD_DIR", "irc/downloads"),
  incompleteDir: dir("INCOMPLETE_DIR", "irc/incomplete"),
  history: z.coerce
    .number()
    .int()
    .positive()
    .parse(e.HISTORY_LIMIT || 2000),
};
const positive = z.number().int().positive();
export const atom = z.string().regex(/^[^\s,\x00-\x1f]+$/);
export const line = z.string().regex(/^[^\r\n\0]*$/);
const optionalAtom = z.union([atom, z.literal("")]);
export const randomWirc = () =>
  "wirc" + String(1000 + Math.floor(Math.random() * 9000));
export const settingsSchema = z
  .object({
    maxConcurrentDownloads: positive.default(2),
    maxPerBot: positive.default(1),
    autoAcceptPolicy: z
      .enum(["requested_only", "prompt", "all"])
      .default("requested_only"),
    speedLimitKBps: z.number().nonnegative().default(0),
    autoExtract: z.boolean().default(false),
    deleteArchiveAfterExtract: z.boolean().default(false),
    preferSslDcc: z.boolean().default(false),
    passiveDccEnabled: z
      .boolean()
      .default(/^(true|1|yes)$/i.test(e.DCC_PASSIVE_ENABLED || "")),
    passivePortMin: port.default(Number(e.DCC_PASSIVE_PORT_MIN || 50000)),
    passivePortMax: port.default(Number(e.DCC_PASSIVE_PORT_MAX || 50020)),
    publicIp: z.union([z.ipv4(), z.literal("")]).default(e.DCC_PUBLIC_IP || ""),
    retryCount: z.number().int().nonnegative().default(3),
    requestTimeoutSec: positive.default(90),
    defaultNick: optionalAtom.default(""),
    defaultAltNick: optionalAtom.default(""),
    defaultUsername: optionalAtom.default(""),
    defaultRealname: line.default("WebIRC"),
    ctcpVersion: line.default(DEFAULT_CTCP_VERSION),
    defaultNickServEmail: line.default(""),
    defaultNickServPassword: line.default(""),
    debugShowPasswords: z.boolean().default(false),
  })
  .strict()
  .refine((s) => s.passivePortMax >= s.passivePortMin);
export const networkSchema = z.object({
  host: atom,
  name: line.default(""),
  port,
  tls: z.boolean().default(false),
  rejectUnauthorized: z.boolean().default(false),
  nick: atom.default(() => randomWirc()),
  altNick: line.default(""),
  username: atom.default(() => randomWirc()),
  realname: line.default("WebIRC"),
  password: line.default(""),
  saslEnabled: z.boolean().default(false),
  saslUseNickServ: z.boolean().default(false),
  saslUsername: line.default(""),
  saslPassword: line.default(""),
  autoJoin: z.array(atom).default([]),
  performCommands: z.array(line).default([]),
  autoConnect: z.boolean().default(false),
});
