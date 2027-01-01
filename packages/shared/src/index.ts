export * from "./parser";
export * from "./filters";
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
  isSearchReply?: boolean;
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
  /** Custom-filtered messages that are not announces. */
  filteredUnread?: number;
  /** The part of announceUnread that custom filters hide even while announces are shown. */
  filteredAnnounceUnread?: number;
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
export interface DuplicateCheckRequest {
  networkId: string;
  bot: string;
  packNumber: number;
  filename?: string;
}
export type DuplicateCheckResult =
  | { duplicate: false }
  | { duplicate: true; filename: string; existingPath: string; completedAt?: number };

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
  plainFallback?: boolean;
  /** The whole file is at `incompletePath` and only has to be moved to the download directory. */
  fileComplete?: boolean;
  createdAt: number;
  updatedAt: number;
  completedAt: number | null;
}
/** Shown until the server reports its own `defaultCtcpVersion`. */
export const DEFAULT_CTCP_VERSION = "WebIRCChat 1.3";
export const CTCP_VERSION_PRESETS = [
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
  /** Hide the chat of a bot after its last transfer completed. */
  autoCloseBotChats: boolean;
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
  /** Empty follows the current release. */
  ctcpVersion: string;
  defaultNickServEmail: string;
  defaultNickServPassword: string;
  debugShowPasswords: boolean;
  debugLogEnabled: boolean;
  chatlogAutoExportOnClear: boolean;
  chatlogExcludeAnnounces: boolean;
  /** Move chat messages beyond HISTORY_LIMIT to rotating text archives. */
  chatlogArchivePruned: boolean;
  /** 0 keeps messages until HISTORY_LIMIT. */
  chatRetentionDays: number;
  chatRetentionIncludeArchives: boolean;
  /** Save the pack index, which lives in memory, once a day. */
  packSnapshotEnabled: boolean;
  /** "HH:MM" in the time zone of the server. */
  packSnapshotTime: string;
  /** Remove packs that were not announced for so many days. 0 keeps them. */
  packMaxAgeDays: number;
}
export type PublicSettings = Omit<Settings, "defaultNickServPassword"> & {
  hasDefaultNickServPassword: boolean;
};
/** filename and path are empty when there was nothing to export. */
export interface ChatlogExport {
  ok: true;
  filename: string;
  path: string;
  messageCount: number;
}
export interface ClearResult extends ChatlogExport {
  exported: boolean;
}
/** Archives of pruned messages. Index 1 is the newest compressed file. */
export interface ArchiveInfo {
  hasTxt: boolean;
  txtBytes: number;
  deepArchives: { index: number; name: string; bytes: number }[];
}
/** Lines in chronological order, with negative IDs that sort before saved messages. */
export interface ArchivePage {
  messages: Message[];
  hasMore: boolean;
  /** Lines to skip from the end of the file for the next page. */
  nextOffset: number;
  totalLines: number;
  label: string;
  /** Changes when a rotation renames the files. Earlier offsets and IDs are then invalid. */
  generation: number;
}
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
  /** When the pack was announced, in milliseconds. A repeated announcement renews it at most once a day. */
  updatedAt?: number;
}

/** A channel on one network. Different networks can use the same channel name. */
export interface NetworkChannel {
  networkId: string;
  channel: string;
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

export function findChannelRequestRule(
  host: string | undefined,
  channel: string | undefined,
  rules: readonly ChannelRequestRule[] = [],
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

/** Bots with |P| in their name only send passive DCC, which needs the plain command. */
export function isPassiveDccBot(bot: string): boolean {
  return bot.toLowerCase().includes("|p|");
}

export function shouldUseChannelRequestSsl(
  rule: ChannelRequestRule,
  bot: string,
  preferSslDcc?: boolean,
): boolean {
  return !!preferSslDcc && !!rule.sslCommandPrefix && !isPassiveDccBot(bot);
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
  category: "connection" | "channel" | "nickserv" | "download" | "system" | "debug";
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
  /** Hide channel messages that match custom-filters.txt. */
  hideCustomFilters: boolean;
  autoScroll: boolean;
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
  hideCustomFilters: true,
  autoScroll: true,
  streamerMode: false,
  onboardingDismissed: false,
  userListOpen: true,
  networkSort: "alpha",
  networkOrder: [],
  muted: {},
  keepUnread: [],
  hidden: [],
};

/** The verbatim content of custom-filters.txt and the number of active rules in it. */
export interface CustomFilters {
  content: string;
  count: number;
}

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
  customFilters?: CustomFilters;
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
  channel_update: Omit<BufferState, "users"> & { networkId: string; users?: User[] };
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
  custom_filters_update: CustomFilters;
  error: string;
  cleared: { networkId: string; target: string };
  server_shutdown: { reason?: string };
}
export type Push = <K extends keyof Events>(type: K, data: Events[K]) => void;
export type ServerEvent = {
  [K in keyof Events]: { type: K; data: Events[K] };
}[keyof Events];
export type ClientAction = { networkId: string; target: string } & (
  { type: "send"; text: string } | { type: "mark_read" }
);
