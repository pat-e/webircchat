export * from "./parser";
export const STATUS = "*status";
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
  mentions: number;
  joined: boolean;
}
export interface NetworkState {
  networkId: string;
  status: "connected" | "connecting" | "reconnecting" | "disconnected";
  nick: string;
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
  status:
    | "queued"
    | "requesting"
    | "waiting_bot"
    | "downloading"
    | "completed"
    | "failed"
    | "cancelled";
  mode: "active" | "passive" | null;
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
export interface Settings {
  maxConcurrentDownloads: number;
  maxPerBot: number;
  autoAcceptPolicy: "requested_only" | "prompt" | "all";
  speedLimitKBps: number;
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
  expiresAt: number;
}
export interface SearchResult extends Pack {
  source: "local";
  host: string;
  networkId?: string;
  channel: string;
  sizeBytes?: number;
}
export interface State {
  networks: PublicNetwork[];
  states: NetworkState[];
  transfers: Transfer[];
  offers: PendingDccOffer[];
  settings: Settings;
}
export interface ChannelListItem {
  channel: string;
  users: number;
  topic: string;
}
export interface Events {
  init_state: State;
  network_state: NetworkState;
  channel_update: BufferState & { networkId: string };
  channel_list: { networkId: string; status: "loading" | "done"; channels: ChannelListItem[] };
  message: Message;
  users_update: { networkId: string; target: string; users: User[] };
  transfer_update: Transfer;
  pending_offer: PendingDccOffer;
  settings_update: Settings;
  offer_removed: string;
  transfer_removed: string;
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
