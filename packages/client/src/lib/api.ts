import type {
  ArchiveInfo,
  ArchivePage,
  ChannelRequestRule,
  ChatlogExport,
  ClearResult,
  CustomFilters,
  DuplicateCheckRequest,
  DuplicateCheckResult,
  Message,
  NetworkChannel,
  NetworkState,
  NickServRequest,
  PublicSettings,
  NetworkPreset,
  PendingDccOffer,
  PublicNetwork,
  SearchResult,
  Settings,
  State,
  Transfer,
  UiPrefs,
} from "@webircchat/shared";

export interface ChannelRequest {
  networkId?: string;
  host?: string;
  requestChannel: string;
  command: string;
  bot?: string;
  packNumber?: number;
  filename?: string;
}

export interface RequestRulesResponse {
  rules: ChannelRequestRule[];
  configPath: string;
  warning?: string;
}

declare global {
  interface Window {
    __BASE_PATH__?: string;
  }
}

/**
 * Resolve the runtime BASE_PATH ("" or "/irc").
 * 1. `window.__BASE_PATH__` if a proxy / host page injected it.
 * 2. Otherwise the directory the page itself was served from — the server serves
 *    index.html at `BASE_PATH/`, so this is correct at "/" and at "/irc/" and
 *    also when a proxy strips the prefix before forwarding.
 */
export function resolveBasePath(): string {
  const injected = typeof window !== "undefined" ? window.__BASE_PATH__ : undefined;
  const raw = typeof injected === "string" && !injected.startsWith("__") ? injected : location.pathname.replace(/[^/]*$/, "");
  return ("/" + raw).replace(/\/{2,}/g, "/").replace(/\/+$/, "");
}

export const BASE_PATH = resolveBasePath();
const TOKEN_KEY = "webircchat.token";

export const getToken = () => {
  try {
    return localStorage.getItem(TOKEN_KEY) || "";
  } catch {
    return "";
  }
};
export const setToken = (t: string) => {
  try {
    if (t) localStorage.setItem(TOKEN_KEY, t);
    else localStorage.removeItem(TOKEN_KEY);
  } catch {
    /* storage unavailable */
  }
};

export class ApiError extends Error {
  constructor(
    message: string,
    public status: number,
  ) {
    super(message);
  }
}

type AuthListener = (usernameRequired: boolean) => void;
let onUnauthorized: AuthListener = () => {};
export const setUnauthorizedHandler = (fn: AuthListener) => (onUnauthorized = fn);

export const apiUrl = (path: string) => `${BASE_PATH}/api${path}`;

export function wsUrl(): string {
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  const token = getToken();
  return `${proto}//${location.host}${BASE_PATH}/ws${token ? `?token=${encodeURIComponent(token)}` : ""}`;
}

function authHeaders(): Record<string, string> {
  // Always send an explicit Authorization header: with it the browser never
  // pops its native Basic-auth dialog on a 401, our login modal handles it.
  return { Authorization: `Bearer ${getToken() || "-"}` };
}

export async function request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  const res = await fetch(apiUrl(path), {
    method,
    signal,
    headers: { ...authHeaders(), ...(body !== undefined ? { "Content-Type": "application/json" } : {}) },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let data: unknown = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = text;
    }
  }
  if (res.status === 401) {
    const usernameRequired = Boolean(data && typeof data === "object" && "usernameRequired" in data && (data as { usernameRequired?: unknown }).usernameRequired);
    onUnauthorized(usernameRequired);
    throw new ApiError("Unauthorized", 401);
  }
  if (!res.ok) {
    const msg =
      data && typeof data === "object" && "error" in data ? String((data as { error: unknown }).error) : `HTTP ${res.status}`;
    throw new ApiError(prettyError(msg), res.status);
  }
  return data as T;
}

/** Zod issues arrive as a JSON string — make them human readable. */
function prettyError(msg: string): string {
  try {
    const issues = JSON.parse(msg);
    if (Array.isArray(issues))
      return issues.map((i: { path?: unknown[]; message?: string }) => `${(i.path || []).join(".") || "value"}: ${i.message}`).join("; ");
  } catch {
    /* plain text */
  }
  return msg;
}

async function downloadAttachment(url: string, name: string) {
  if (!getToken()) {
    const a = document.createElement("a");
    a.href = url;
    a.download = name;
    document.body.appendChild(a);
    a.click();
    a.remove();
    return;
  }
  const res = await fetch(url, { headers: authHeaders() });
  if (!res.ok) throw new ApiError(`HTTP ${res.status}`, res.status);
  saveBlob(await res.blob(), name);
}

/** Save a blob as a file through the browser's download. */
export function saveBlob(blob: Blob, name: string) {
  const obj = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = obj;
  a.download = name;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(obj), 30_000);
}

export interface ServerConfig {
  basePath: string;
  downloadDir?: string;
  incompleteDir?: string;
  chatlogDir?: string;
  debugLogDir?: string;
  /** Current or most recent debug trace. Empty before the first. */
  debugLogFile?: string;
  configDir?: string;
  /** CTCP VERSION reply while `ctcpVersion` is empty. */
  defaultCtcpVersion?: string;
  historyLimit?: number;
  authEnabled?: boolean;
  authUsernameEnabled?: boolean;
  externalAuth?: string;
}
export interface ParsedPaste {
  urls: { host: string; port: number; tls: boolean; channels: string[] }[];
  requests: { bot: string; packNumber: number }[];
}
export interface NetworkInput {
  name?: string;
  host: string;
  port: number;
  tls: boolean;
  rejectUnauthorized: boolean;
  nick?: string;
  altNick?: string;
  username?: string;
  realname?: string;
  password?: string;
  saslEnabled?: boolean;
  saslUseNickServ?: boolean;
  saslUsername?: string;
  saslPassword?: string;
  autoJoin: string[];
  performCommands?: string[];
  autoConnect: boolean;
}

const enc = encodeURIComponent;

/** Is the server up? Public endpoint, so it never triggers the login modal. */
async function healthz(): Promise<boolean> {
  try {
    const signal = typeof AbortSignal.timeout === "function" ? AbortSignal.timeout(4000) : undefined;
    return (await fetch(`${BASE_PATH}/healthz`, { cache: "no-store", signal })).ok;
  } catch {
    return false;
  }
}

export const api = {
  healthz,
  ackAlert: (id: string) => request("POST", `/alerts/${encodeURIComponent(id)}/ack`),
  ackAllAlerts: () => request("POST", "/alerts/ack-all"),
  purgeAlerts: (body: { olderThanDays?: number | null; includeActive?: boolean }) =>
    request("POST", "/alerts/purge", body),
  exportAlerts: () => downloadAttachment(apiUrl("/alerts/export"), "webircchat-alerts.txt"),
  /** Posts a request command in a channel. The server joins the channel first if needed. */
  channelRequest: (r: ChannelRequest) =>
    request<{ ok: true; networkId: string; channel: string; command: string }>("POST", "/xdcc/channel-request", r),
  requestRules: () => request<RequestRulesResponse>("GET", "/request-rules"),
  presets: () => request<{ presets: NetworkPreset[]; includeDefaults: boolean; manualPath: string; configPath: string; warning?: string }>("GET", "/presets"),
  config: () => request<ServerConfig>("GET", "/config"),
  state: () => request<State>("GET", "/state"),
  createNetwork: (n: NetworkInput) => request<PublicNetwork>("POST", "/networks", n),
  updateNetwork: (id: string, n: Partial<NetworkInput>) => request<PublicNetwork>("PATCH", `/networks/${enc(id)}`, n),
  deleteNetwork: (id: string) => request<{ ok: true }>("DELETE", `/networks/${enc(id)}`),
  connect: (id: string) => request<NetworkState>("POST", `/networks/${enc(id)}/connect`),
  disconnect: (id: string) => request<NetworkState>("POST", `/networks/${enc(id)}/disconnect`),
  messages: (id: string, target: string, before?: number, limit = 100, opts?: { hideAnnounces?: boolean; hideEvents?: boolean; hideFiltered?: boolean }) => {
    const q = new URLSearchParams({ target, limit: String(limit) });
    if (before !== undefined) q.set("before", String(before));
    if (opts?.hideAnnounces) q.set("hideAnnounces", "1");
    if (opts?.hideEvents) q.set("hideEvents", "1");
    if (opts?.hideFiltered) q.set("hideFiltered", "1");
    return request<Message[]>("GET", `/networks/${enc(id)}/messages?${q}`);
  },
  archiveInfo: (id: string, target: string) => request<ArchiveInfo>("GET", `/networks/${enc(id)}/archive/info?${new URLSearchParams({ target })}`),
  unloadArchive: (id: string, target: string) => request<{ ok: true }>("POST", `/networks/${enc(id)}/archive/unload`, { target }),
  /** Index 0 is the text archive, the others are compressed. */
  archiveMessages: (id: string, target: string, index: number, offset = 0, limit = 100) => {
    const q = new URLSearchParams({ target, tier: index ? "gz" : "txt" });
    if (index) q.set("index", String(index));
    q.set("offset", String(offset));
    q.set("limit", String(limit));
    return request<ArchivePage>("GET", `/networks/${enc(id)}/archive/messages?${q}`);
  },
  send: (id: string, target: string, text: string) => request<{ ok: true }>("POST", `/networks/${enc(id)}/send`, { target, text }),
  nickServ: (id: string, input: NickServRequest) => request<{ ok: true }>("POST", `/networks/${enc(id)}/nickserv`, input),
  read: (id: string, target: string) => request<{ ok: true }>("POST", `/networks/${enc(id)}/read`, { target }),
  exportChatlog: (networkId: string, target: string) => request<ChatlogExport>("POST", `/networks/${enc(networkId)}/export`, { target }),
  clearChat: (networkId: string, target: string) => request<ClearResult>("POST", `/networks/${enc(networkId)}/clear`, { target }),
  checkDuplicate: async (items: DuplicateCheckRequest[]) => {
    const body = items.length === 1 ? items[0] : { items };
    const result = await request<DuplicateCheckResult | DuplicateCheckResult[]>("POST", "/xdcc/check-duplicate", body, AbortSignal.timeout(5000));
    return Array.isArray(result) ? result : [result];
  },
  enqueue: (networkId: string, channel: string, bot: string, packNumber: number, filename?: string) =>
    request<Transfer>("POST", "/xdcc/transfers", { networkId, channel, bot, packNumber, ...(filename ? { filename } : {}) }),
  pause: (id: string) => request<Transfer>("POST", `/xdcc/transfers/${enc(id)}/pause`),
  resume: (id: string) => request<Transfer>("POST", `/xdcc/transfers/${enc(id)}/resume`),
  resumeAll: () => request<{ ok: true }>("POST", "/xdcc/transfers/resume-all"),
  setAutoResume: (id: string, autoResume: boolean) => request<Transfer>("PATCH", `/xdcc/transfers/${enc(id)}`, { autoResume }),
  setAutoResumeAll: (enabled: boolean) => request<{ ok: true }>("POST", "/xdcc/transfers/auto-resume", { enabled }),
  cancel: (id: string) => request<Transfer>("POST", `/xdcc/transfers/${enc(id)}/cancel`),
  retry: (id: string) => request<Transfer>("POST", `/xdcc/transfers/${enc(id)}/retry`),
  removeTransfer: (id: string) => request<{ ok: true }>("DELETE", `/xdcc/transfers/${enc(id)}`),
  clearTransfers: () => request<{ ok: true }>("POST", "/xdcc/transfers/clear"),
  acceptOffer: (id: string) => request<Transfer>("POST", `/xdcc/offers/${enc(id)}/accept`),
  rejectOffer: (id: string) => request<{ ok: true }>("POST", `/xdcc/offers/${enc(id)}/reject`),
  offers: () => request<PendingDccOffer[]>("GET", "/xdcc/offers"),
  parse: (text: string, bot?: string) => request<ParsedPaste>("POST", "/xdcc/parse", { text, ...(bot ? { bot } : {}) }),
  importPaste: (p: { text: string; networkId?: string; channel?: string; bot?: string; filename?: string }) => {
    const body: Record<string, string> = { text: p.text };
    if (p.networkId) body.networkId = p.networkId;
    if (p.channel) body.channel = p.channel;
    if (p.bot) body.bot = p.bot;
    if (p.filename) body.filename = p.filename;
    return request<Transfer[]>("POST", "/xdcc/import", body);
  },
  /** The server returns at most 500 matches: the newest ones, or the oldest ones of the whole index with order "oldest". */
  search: (q: string, source = "local", signal?: AbortSignal, filters?: { networkId?: string; channel?: string; bot?: string; order?: "newest" | "oldest" }) => {
    const params = new URLSearchParams({ q, source });
    if (filters?.networkId) params.set("networkId", filters.networkId);
    if (filters?.channel) params.set("channel", filters.channel);
    if (filters?.bot) params.set("bot", filters.bot);
    if (filters?.order === "oldest") params.set("order", "oldest");
    return request<{ results: SearchResult[]; warnings: string[]; totalIndexed?: number; channels?: string[]; networkChannels?: NetworkChannel[]; bots?: string[] }>("GET", `/xdcc/search?${params}`, undefined, signal);
  },
  settings: () => request<PublicSettings>("GET", "/settings"),
  saveSettings: (s: Partial<Settings>) => request<PublicSettings>("PATCH", "/settings", s),
  getExtractPasswords: () => request<{ content: string; count: number; path: string }>("GET", "/extract-passwords"),
  saveExtractPasswords: (content: string) => request<{ content: string; count: number; path: string }>("PUT", "/extract-passwords", { content }),
  /** Also makes the server apply changes that were made to the file by hand. */
  getCustomFilters: () => request<CustomFilters & { path: string }>("GET", "/custom-filters"),
  saveCustomFilters: (content: string) => request<CustomFilters & { path: string }>("PUT", "/custom-filters", { content }),
  saveUiPrefs: (p: Partial<UiPrefs>) => request<UiPrefs>("PATCH", "/ui-prefs", p),
  resetServer: () => request<{ ok: true }>("POST", "/reset"),
};
