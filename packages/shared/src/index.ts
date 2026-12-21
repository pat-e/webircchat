export * from "./parser";
export const STATUS = "*status";
export interface NetworkPreset {
  id: string;
  name: string;
  host: string;
  port: number;
  tls: boolean;
  rejectUnauthorized?: boolean;
  language?: string;
  autoJoin?: string[];
  builtIn?: boolean;
}

export const BUILTIN_NETWORK_PRESETS: NetworkPreset[] = [
  { id: "abandoned", name: "Abandoned-IRC", host: "irc.abandoned-irc.net", port: 6697, tls: true, language: "English", builtIn: true },
  { id: "abjects", name: "Abjects", host: "irc.abjects.net", port: 6697, tls: true, language: "English", builtIn: true },
  { id: "arabaphenix", name: "ArabaPhenix", host: "irc.arabaphenix.it", port: 6667, tls: false, language: "Italian", builtIn: true },
  { id: "coreirc", name: "CoreIRC", host: "irc.coreirc.net", port: 6697, tls: true, language: "English", builtIn: true },
  { id: "devilirc", name: "DevilIRC", host: "irc.devilirc.net", port: 6667, tls: false, language: "Italian", builtIn: true },
  { id: "ircfiles", name: "IRC-Files", host: "irc.irc-files.org", port: 6667, tls: false, language: "Italian", builtIn: true },
  { id: "irchighway", name: "IRCHighway", host: "irc.irchighway.net", port: 6697, tls: true, rejectUnauthorized: false, language: "English", builtIn: true },
  { id: "libera", name: "Libera.Chat", host: "irc.libera.chat", port: 6697, tls: true, language: "English / Intl", builtIn: true },
  { id: "openjoke", name: "OpenJoke", host: "irc.openjoke.org", port: 6697, tls: true, rejectUnauthorized: false, language: "Italian", builtIn: true },
  { id: "pureirc", name: "PureIRC", host: "irc.pureirc.com", port: 6697, tls: true, rejectUnauthorized: false, language: "English", builtIn: true },
  { id: "rizon", name: "Rizon", host: "irc.rizon.net", port: 6697, tls: true, language: "English", builtIn: true },
  { id: "scenep2p", name: "SceneP2P", host: "irc.scenep2p.net", port: 6697, tls: true, language: "English", builtIn: true },
  { id: "terrachat", name: "TerraChat", host: "irc.terrachat.cl", port: 6697, tls: true, rejectUnauthorized: false, language: "Spanish", builtIn: true },
  { id: "undernet", name: "UnderNet", host: "irc.undernet.org", port: 6667, tls: false, language: "English / Intl", builtIn: true },
  { id: "williamgattone", name: "WilliamGattone", host: "irc.williamgattone.it", port: 6697, tls: true, rejectUnauthorized: false, language: "Italian", builtIn: true },
];

export interface Network {
  id: string;
  name: string;
  host: string;
  port: number;
  tls: boolean;
  rejectUnauthorized: boolean;
  nick: string;
  altNick: string;
  username: string;
  realname: string;
  password: string;
  saslEnabled?: boolean;
  saslUseNickServ?: boolean;
  saslUsername: string;
  saslPassword: string;
  autoJoin: string[];
  performCommands: string[];
  autoConnect: boolean;
  createdAt: number;
}
export type PublicNetwork = Omit<
  Network,
  "password" | "saslPassword" | "performCommands"
>;
export interface Pack {
  bot: string;
  packNumber: number;
  size?: string;
  filename?: string;
}
export interface Message {
  id: number;
  networkId: string;
  target: string;
  type:
    | "privmsg"
    | "notice"
    | "action"
    | "join"
    | "part"
    | "quit"
    | "nick"
    | "topic"
    | "system"
    | "error"
    | "ctcp";
  fromNick: string;
  text: string;
  timestamp: number;
  isMention: boolean;
  detectedPacks: Pack[];
}
export interface User {
  nick: string;
  modes: string[];
  prefix: string;
}
export interface BufferState {
  target: string;
  topic: string;
  users: User[];
  unread: number;
  announceUnread?: number;
  mentions: number;
  joined: boolean;
}
export interface NetworkState {
  networkId: string;
  status: "connected" | "connecting" | "reconnecting" | "disconnected";
  nick: string;
  identified?: boolean;
  connectedAt?: number;
  nickSince?: number;
  buffers: BufferState[];
}
export interface Transfer {
  id: string;
  networkId: string;
  channel: string;
  bot: string;
  packNumber: number;
  filename: string;
  totalBytes: number | null;
  receivedBytes: number;
  autoResume: boolean;
  status:
    | "queued"
    | "paused"
    | "requesting"
    | "waiting_bot"
    | "downloading"
    | "extracting"
    | "completed"
    | "failed"
    | "cancelled";
  mode: "active" | "passive" | "active_ssl" | "passive_ssl" | null;
  queuePosition: number | null;
  statusMessage: string;
  error: string | null;
  localPath: string | null;
  incompletePath: string | null;
  speedBps: number;
  etaSeconds: number | null;
  retries: number;
  createdAt: number;
  updatedAt: number;
  completedAt: number | null;
}
export const DEFAULT_CTCP_VERSION = "WebIRCChat 1.1";
export const CTCP_VERSION_PRESETS = [
  { value: "WebIRCChat 1.1", label: "WebIRCChat 1.1 (Default)" },
  { value: "HexChat 2.16.1", label: "HexChat 2.16.1" },
  { value: "mIRC v7.75", label: "mIRC v7.75" },
  { value: "Irssi 1.4.5", label: "Irssi 1.4.5" },
  { value: "WeeChat 4.2.2", label: "WeeChat 4.2.2" },
  { value: "AdiIRC 4.2", label: "AdiIRC 4.2" },
] as const;

export interface Settings {
  maxConcurrentDownloads: number;
  maxPerBot: number;
  autoAcceptPolicy: "requested_only" | "prompt" | "all";
  speedLimitKBps: number;
  autoExtract: boolean;
  deleteArchiveAfterExtract: boolean;
  preferSslDcc: boolean;
  passiveDccEnabled: boolean;
  passivePortMin: number;
  passivePortMax: number;
  publicIp: string;
  retryCount: number;
  requestTimeoutSec: number;
  defaultNick: string;
  defaultAltNick: string;
  defaultUsername: string;
  defaultRealname: string;
  ctcpVersion: string;
  defaultNickServEmail: string;
  defaultNickServPassword: string;
  debugShowPasswords: boolean;
}
export type PublicSettings = Omit<Settings, "defaultNickServPassword"> & {
  hasDefaultNickServPassword: boolean;
};
export const nickServCredential = /^\s*(REGISTER|IDENTIFY|SET\s+PASSWORD|VERIFY|CONFIRM)\s+/i;
export interface NickServRequest {
  action: "register" | "identify" | "verify";
  password?: string;
  useDefaultPassword?: boolean;
  email?: string;
  code?: string;
  rawCommand?: string;
  savePerform?: boolean;
  saveAsDefault?: boolean;
}
export interface PendingDccOffer {
  id: string;
  networkId: string;
  bot: string;
  filename: string;
  port: number;
  ip: string;
  totalBytes: number | null;
  token?: string;
  ssl?: boolean;
  expiresAt: number;
}
export interface SearchResult extends Pack {
  source: "local";
  host: string;
  networkId?: string;
  channel: string;
  sizeBytes?: number;
}

export interface ChannelRequestRule {
  id: string;
  host?: string;
  announceChannel: string;
  requestChannel: string;
  commandPrefix: string;
  sslCommandPrefix?: string;
  note: string;
}

export const CHANNEL_REQUEST_RULES: ChannelRequestRule[] = [
  {
    id: "abjects-beast-xdcc",
    host: "abjects.net",
    announceChannel: "#beast-xdcc",
    requestChannel: "#beast-chat",
    commandPrefix: "!get",
    note: "Packs announced in #BEAST-XDCC are requested manually in #beast-chat using !get instead of /msg <bot> xdcc send.",
  },
  {
    id: "scenep2p-the-source",
    host: "scenep2p.net",
    announceChannel: "#the.source",
    requestChannel: "#THE.LOUNGE",
    commandPrefix: "!get",
    sslCommandPrefix: "!sget",
    note: "Packs announced in #THE.SOURCE are requested manually in #THE.LOUNGE using !get (or !sget for TLS). SceneP2P recommends joining #THE.SOURCE.NOSPAM instead of #THE.SOURCE to avoid list spam.",
  },
  {
    id: "scenep2p-the-source-nospam",
    host: "scenep2p.net",
    announceChannel: "#the.source.nospam",
    requestChannel: "#THE.LOUNGE",
    commandPrefix: "!get",
    sslCommandPrefix: "!sget",
    note: "Packs announced in #THE.SOURCE.NOSPAM are requested manually in #THE.LOUNGE using !get (or !sget for TLS).",
  },
];

export function findChannelRequestRule(
  host: string | undefined,
  channel: string | undefined,
  rules: readonly ChannelRequestRule[] = CHANNEL_REQUEST_RULES,
): ChannelRequestRule | undefined {
  if (!channel) return undefined;
  const ch = channel.trim().toLowerCase();
  const h = (host || "").trim().toLowerCase();
  return rules.find(
    (r) =>
      r.announceChannel.toLowerCase() === ch &&
      (!r.host || !h || h.includes(r.host.toLowerCase())),
  );
}

export function formatChannelRequestCommand(
  rule: ChannelRequestRule,
  pack: { bot: string; packNumber: number; filename?: string },
  opts?: { ssl?: boolean },
): string {
  const prefix = opts?.ssl && rule.sslCommandPrefix ? rule.sslCommandPrefix : rule.commandPrefix;
  const arg = pack.filename?.trim() || `#${pack.packNumber}`;
  return `${prefix} ${arg}`;
}
export interface Alert {
  id: string;
  key: string;
  category: "connection" | "channel" | "nickserv" | "download" | "system";
  networkId: string | null;
  networkName: string;
  target: string;
  title: string;
  message: string;
  status: "active" | "resolved" | "acknowledged";
  resolutionNote: string | null;
  count: number;
  createdAt: number;
  updatedAt: number;
  resolvedAt: number | null;
}

export type MutePreset = "15m" | "1h" | "3h" | "8h" | "24h" | "forever";
export interface MuteEntry {
  until: number | null;
  preset: MutePreset;
}
export interface UiPrefs {
  monospace: boolean;
  showEvents: boolean;
  hideAnnounces: boolean;
  streamerMode: boolean;
  onboardingDismissed?: boolean;
  userListOpen: boolean;
  networkSort: "alpha" | "manual";
  networkOrder: string[];
  muted: Record<string, MuteEntry>;
  keepUnread: string[];
  hidden: string[];
}
export const DEFAULT_UI_PREFS: UiPrefs = {
  monospace: false,
  showEvents: true,
  hideAnnounces: false,
  streamerMode: false,
  onboardingDismissed: false,
  userListOpen: true,
  networkSort: "alpha",
  networkOrder: [],
  muted: {},
  keepUnread: [],
  hidden: [],
};

export interface State {
  requestRules?: ChannelRequestRule[];
  alerts: Alert[];
  networks: PublicNetwork[];
  states: NetworkState[];
  transfers: Transfer[];
  offers: PendingDccOffer[];
  settings: PublicSettings;
  uiPrefs?: UiPrefs;
  uiPrefsInitialized?: boolean;
}
export interface ChannelListItem {
  channel: string;
  users: number;
  topic: string;
}
export function parseWaitDurationSeconds(
  text: string,
): { seconds: number; kind: "nick" | "connect" | "wait" } | null {
  const plain = text.replace(/\x03\d{0,2}(?:,\d{1,2})?|[\x00-\x1f]/g, "");
  const m = plain.match(
    /(using this nick|connected|online|wait|try again|cooldown|please wait).{0,45}?(?:at least\s+|for\s+|in\s+)?(\d+)\s*(seconds?|secs?|minutes?|mins?)\b/i,
  );
  if (!m) return null;
  const n = Number(m[2]);
  if (!Number.isFinite(n) || n <= 0 || n > 3600) return null;
  const unit = m[3].toLowerCase();
  const seconds = unit.startsWith("m") ? n * 60 : n;
  const cue = m[1].toLowerCase();
  const kind = cue.includes("nick")
    ? "nick"
    : cue.includes("connect") || cue.includes("online")
      ? "connect"
      : "wait";
  return { seconds, kind };
}
export interface Events {
  init_state: State;
  network_state: NetworkState;
  channel_update: BufferState & { networkId: string };
  channel_list: {
    networkId: string;
    status: "loading" | "done" | "cooldown";
    channels: ChannelListItem[];
    message?: string;
    retryAt?: number;
  };
  message: Message;
  messages_masked: { id: number; networkId: string; target: string; text: string }[];
  users_update: { networkId: string; target: string; users: User[] };
  transfer_update: Transfer;
  pending_offer: PendingDccOffer;
  settings_update: PublicSettings;
  nickserv_prompt: { networkId: string; channel?: string; reason: string };
  offer_removed: string;
  transfer_removed: string;
  alert_update: Alert;
  alerts_sync: Alert[];
  ui_prefs_update: UiPrefs;
  error: string;
  cleared: { networkId: string; target: string };
}
export type Push = <K extends keyof Events>(type: K, data: Events[K]) => void;
export type ServerEvent = {
  [K in keyof Events]: { type: K; data: Events[K] };
}[keyof Events];
export type ClientAction = { networkId: string; target: string } & (
  { type: "send"; text: string } | { type: "mark_read" }
);
