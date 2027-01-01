import { useSyncExternalStore } from "react";
import {
  DEFAULT_UI_PREFS,
  formatChannelRequestCommand,
  isTransferCompleted,
  isXdccAnnounce,
  matchesCustomFilter,
  parseCustomFilters,
  shouldUseChannelRequestSsl,
  type Alert,
  type ArchiveInfo,
  type BufferState,
  type ChannelListItem,
  type ChannelRequestRule,
  type CustomFilterRules,
  type CustomFilters,
  type DuplicateCheckRequest,
  type DuplicateCheckResult,
  type Message,
  type MuteEntry,
  type MutePreset,
  type NetworkState,
  type PendingDccOffer,
  type PublicNetwork,
  type ServerEvent,
  type PublicSettings,
  type Events,
  type State,
  type Transfer,
  type UiPrefs,
} from "@webircchat/shared";
import { api, ApiError, getToken, setToken, setUnauthorizedHandler, wsUrl } from "./api";
import { isChannel, stripFormat } from "./format";

export const STATUS = "*status";
export type View = "chat" | "downloads" | "search" | "settings" | "alerts";
export interface ActiveBuffer {
  networkId: string;
  target: string;
}
export interface Toast {
  id: number;
  kind: "info" | "success" | "error";
  text: string;
}
export interface Prefs {
  monospace: boolean;
  showEvents: boolean;
  hideAnnounces: boolean;
  hideCustomFilters: boolean;
  autoScroll: boolean;
  streamerMode: boolean;
  onboardingDismissed: boolean;
  userListOpen: boolean;
  networkSort: "alpha" | "manual";
  networkOrder: string[];
}
interface HistoryState {
  loaded: boolean;
  loading: boolean;
  more: boolean;
}
export interface ArchiveBookmark {
  tier: "live" | "txt" | "gz";
  index: number;
  /** Lines after the bookmarked message, including hidden lines. */
  offset: number;
  messageId: number;
  label: string;
  timestamp: number;
  preview: string;
}
/** An archive file that the user chose to load. */
export interface OpenArchive {
  /** 0 is the text archive, the others are compressed. */
  index: number;
  /** Lines read so far, from the end of the file. */
  offset: number;
  hasMore: boolean;
  label: string;
  /** Stable IDs are consecutive, so endId - messageId gives the raw line offset. */
  endId: number;
  /** A direct bookmark jump can leave newer pages in this file. */
  newerOffset: number;
}
export interface ArchiveState {
  info: ArchiveInfo;
  /** From new to old. Only the last one can have more. */
  opened: OpenArchive[];
  loading: boolean;
  /** The last page failed, so loading waits for a click. */
  failed: boolean;
  generation?: number;
}
export interface AppState {
  ready: boolean;
  ws: "connecting" | "open" | "closed";
  /** The server is down. Only /healthz is polled until it is back. */
  offline: boolean;
  offlineReason: "shutdown" | "disconnected" | null;
  offlineChecking: boolean;
  authRequired: boolean;
  authUsernameRequired: boolean;
  requestRules: ChannelRequestRule[];
  customFilters: CustomFilters & { rules: CustomFilterRules };
  networks: PublicNetwork[];
  netStates: Record<string, NetworkState>;
  alerts: Alert[];
  transfers: Transfer[];
  offers: PendingDccOffer[];
  settings: PublicSettings | null;
  nickServPrompt: Events["nickserv_prompt"] | null;
  nickServModal: { networkId: string; channel?: string; reason?: string } | null;
  messages: Record<string, Message[]>;
  history: Record<string, HistoryState>;
  /** Archives discovered after saved history or opened directly from a bookmark. */
  archive: Record<string, ArchiveState>;
  archiveBookmarks: Record<string, ArchiveBookmark>;
  view: View;
  active: ActiveBuffer | null;
  hidden: Record<string, true>;
  muted: Record<string, MuteEntry>;
  keepUnread: Record<string, true>;
  /** Latest message ID per buffer when it was last left. */
  lastReadIds: Record<string, number>;
  /** Where the previous visit to the visible buffer ended. Stays fixed during a visit. */
  visitReadMarker: { key: string; afterId: number } | null;
  toasts: Toast[];
  sidebarOpen: boolean;
  prefs: Prefs;
  focusRequest: ActiveBuffer | null;
  firstRunOpen: boolean;
  channelList: Events["channel_list"] | null;
  channelListCache: Record<string, ChannelListItem[]>;
  duplicatePrompts: { matches: Extract<DuplicateCheckResult, { duplicate: true }>[]; resolve: (confirmed: boolean) => void }[];
}

export const bufKey = (networkId: string, target: string) => `${networkId}\n${target.toLowerCase()}`;
const toServerKey = (k: string) => {
  const i = k.indexOf("\n");
  return i >= 0 ? `${k.slice(0, i)}/${k.slice(i + 1)}` : k;
};
const fromServerKey = (k: string) => {
  const i = k.indexOf("/");
  return i >= 0 ? `${k.slice(0, i)}\n${k.slice(i + 1).toLowerCase()}` : k;
};
export const MUTE_OPTIONS: { preset: MutePreset; label: string; ms: number | null }[] = [
  { preset: "15m", label: "For 15 Minutes", ms: 15 * 60_000 },
  { preset: "1h", label: "For 1 Hour", ms: 60 * 60_000 },
  { preset: "3h", label: "For 3 Hours", ms: 3 * 60 * 60_000 },
  { preset: "8h", label: "For 8 Hours", ms: 8 * 60 * 60_000 },
  { preset: "24h", label: "For 24 Hours", ms: 24 * 60 * 60_000 },
  { preset: "forever", label: "Until I turn it back on", ms: null },
];
export function isMutedEntry(entry: MuteEntry | undefined, now = Date.now()): boolean {
  return !!entry && (entry.until === null || entry.until > now);
}
export function formatMuteRemaining(entry: MuteEntry | undefined, now = Date.now()): string | null {
  if (!entry || entry.until === null) return null;
  const diff = entry.until - now;
  if (diff <= 0) return null;
  const mins = Math.ceil(diff / 60_000);
  if (mins < 60) return `${mins}m`;
  const hrs = Math.floor(mins / 60);
  const rem = mins % 60;
  return rem ? `${hrs}h ${rem}m` : `${hrs}h`;
}
const MAX_MESSAGES = 1500;
/** Limit for the open buffer after the user loaded more than MAX_MESSAGES. */
const MAX_VIEWED = 10_000;
const PREFS_KEY = "webircchat.prefs";
const HIDDEN_KEY = "webircchat.hidden";
const MUTED_KEY = "webircchat.muted";
const KEEP_UNREAD_KEY = "webircchat.keepUnread";
const LAST_READ_KEY = "webircchat:lastReadIds";
const MAX_LAST_READ = 500;
const BOOKMARKS_KEY = "webircchat:archiveBookmarks";

function load<T>(key: string, fallback: T): T {
  try {
    const raw = localStorage.getItem(key);
    return raw ? { ...fallback, ...JSON.parse(raw) } : fallback;
  } catch {
    return fallback;
  }
}
function loadMuted(): Record<string, MuteEntry> {
  try {
    const raw = localStorage.getItem(MUTED_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    const out: Record<string, MuteEntry> = {};
    const now = Date.now();
    for (const [k, v] of Object.entries(parsed)) {
      if (v === true) out[k] = { until: null, preset: "forever" };
      else if (v && typeof v === "object" && "preset" in v) {
        const entry = v as MuteEntry;
        if (entry.until === null || entry.until > now) out[k] = entry;
      }
    }
    return out;
  } catch {
    return {};
  }
}
function hasLocalUiData(): boolean {
  try {
    return !!(
      localStorage.getItem(PREFS_KEY) ||
      localStorage.getItem(MUTED_KEY) ||
      localStorage.getItem(KEEP_UNREAD_KEY) ||
      localStorage.getItem(HIDDEN_KEY)
    );
  } catch {
    return false;
  }
}
function save(key: string, value: unknown) {
  try {
    localStorage.setItem(key, JSON.stringify(value));
  } catch {
    /* ignore */
  }
}

const compileFilters = ({ content, count }: CustomFilters) => ({ content, count, rules: parseCustomFilters(content) });
const NO_FILTERS: CustomFilters = { content: "", count: 0 };

let state: AppState = {
  ready: false,
  ws: "connecting",
  offline: false,
  offlineReason: null,
  offlineChecking: false,
  authRequired: false,
  authUsernameRequired: false,
  requestRules: [],
  customFilters: compileFilters(NO_FILTERS),
  networks: [],
  netStates: {},
  alerts: [],
  transfers: [],
  offers: [],
  settings: null,
  nickServPrompt: null,
  nickServModal: null,
  messages: {},
  history: {},
  archive: {},
  archiveBookmarks: load<Record<string, ArchiveBookmark>>(BOOKMARKS_KEY, {}),
  view: "chat",
  active: null,
  hidden: load<Record<string, true>>(HIDDEN_KEY, {}),
  muted: loadMuted(),
  keepUnread: load<Record<string, true>>(KEEP_UNREAD_KEY, {}),
  lastReadIds: load<Record<string, number>>(LAST_READ_KEY, {}),
  visitReadMarker: null,
  toasts: [],
  sidebarOpen: false,
  prefs: load<Prefs>(PREFS_KEY, {
    monospace: DEFAULT_UI_PREFS.monospace,
    showEvents: DEFAULT_UI_PREFS.showEvents,
    hideAnnounces: DEFAULT_UI_PREFS.hideAnnounces,
    hideCustomFilters: DEFAULT_UI_PREFS.hideCustomFilters,
    autoScroll: DEFAULT_UI_PREFS.autoScroll,
    streamerMode: DEFAULT_UI_PREFS.streamerMode,
    onboardingDismissed: false,
    userListOpen: DEFAULT_UI_PREFS.userListOpen,
    networkSort: DEFAULT_UI_PREFS.networkSort,
    networkOrder: [],
  }),
  focusRequest: null,
  firstRunOpen: false,
  channelList: null,
  channelListCache: {},
  duplicatePrompts: [],
};
const listeners = new Set<() => void>();

const visibleKey = (s: AppState) => (s.view === "chat" && s.active ? bufKey(s.active.networkId, s.active.target) : null);
/** Remember how far a buffer was read. Without loaded messages, the old position stays. */
function recordLastRead(key: string) {
  const id = state.messages[key]?.at(-1)?.id;
  if (id === undefined || id < 0 || state.lastReadIds[key] === id) return;
  // The key moves to the end, so the cap drops the buffers left longest ago.
  const { [key]: _, ...rest } = state.lastReadIds;
  const lastReadIds = Object.fromEntries([...Object.entries(rest), [key, id] as const].slice(-MAX_LAST_READ));
  save(LAST_READ_KEY, lastReadIds);
  state = { ...state, lastReadIds };
}
/** Runs inside setState, so every way of switching buffers or views is covered. */
function changeVisit(from: string | null, to: string | null) {
  if (from === to) return;
  if (from) recordLastRead(from);
  const afterId = to ? state.lastReadIds[to] : undefined;
  state = { ...state, visitReadMarker: to && afterId !== undefined ? { key: to, afterId } : null };
}
if (typeof window !== "undefined") {
  const onLeavePage = () => {
    const key = visibleKey(state);
    if (key) recordLastRead(key);
  };
  window.addEventListener("beforeunload", onLeavePage);
  // Mobile browsers often skip beforeunload.
  window.addEventListener("pagehide", onLeavePage);
}

export const getState = () => state;
/** Content of the custom filters while they hide something. */
const activeFilters = (s: AppState) => (s.prefs.hideCustomFilters && s.customFilters.count ? s.customFilters.content : "");
export function setState(patch: Partial<AppState> | ((s: AppState) => Partial<AppState>)) {
  const prev = state;
  state = { ...prev, ...(typeof patch === "function" ? patch(prev) : patch) };
  // Local edits, synced preferences and snapshots all change the same page boundaries.
  if (
    state.prefs.hideAnnounces !== prev.prefs.hideAnnounces ||
    state.prefs.showEvents !== prev.prefs.showEvents ||
    activeFilters(state) !== activeFilters(prev)
  ) {
    cacheEpoch++;
    state.history = {};
    state.archive = {};
    state.messages = withoutArchived(state.messages);
  }
  if (state.active !== prev.active || state.view !== prev.view) changeVisit(visibleKey(prev), visibleKey(state));
  listeners.forEach((l) => l());
}
const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => listeners.delete(l);
};
/** Subscribe to a slice. The selector must return a referentially stable value. */
export function useStore<T>(selector: (s: AppState) => T): T {
  return useSyncExternalStore(subscribe, () => selector(state));
}

// ---------------------------------------------------------------- toasts
let toastId = 0;
export function toast(kind: Toast["kind"], text: string) {
  const id = ++toastId;
  setState((s) => ({ toasts: [...s.toasts.slice(-4), { id, kind, text }] }));
  setTimeout(() => dismissToast(id), kind === "error" ? 7000 : 3500);
}
export const dismissToast = (id: number) => setState((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) }));
export const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));
export function guard<T>(p: Promise<T>, okText?: string): Promise<T | undefined> {
  return p.then(
    (v) => {
      if (okText) toast("success", okText);
      return v;
    },
    (e) => {
      if (!(e instanceof ApiError && e.status === 401)) toast("error", errText(e));
      return undefined;
    },
  );
}

// ---------------------------------------------------------------- prefs & nav
let muteExpiryTimer: ReturnType<typeof setTimeout> | undefined;
function scheduleMuteExpiry(muted: Record<string, MuteEntry>) {
  clearTimeout(muteExpiryTimer);
  let soonest = Infinity;
  const now = Date.now();
  for (const e of Object.values(muted)) {
    if (e.until !== null && e.until > now && e.until < soonest) soonest = e.until;
  }
  if (!Number.isFinite(soonest)) return;
  const delay = Math.min(Math.max(1000, soonest - now + 250), 2_147_000_000);
  muteExpiryTimer = setTimeout(() => {
    const current = state.muted;
    const pruned: Record<string, MuteEntry> = {};
    let changed = false;
    const t = Date.now();
    for (const [k, e] of Object.entries(current)) {
      if (isMutedEntry(e, t)) pruned[k] = e;
      else changed = true;
    }
    if (changed) {
      save(MUTED_KEY, pruned);
      setState({ muted: pruned });
      syncUiPrefs({ muted: serializeMuted(pruned) });
    }
    scheduleMuteExpiry(pruned);
  }, delay);
}
function serializeMuted(muted: Record<string, MuteEntry>): Record<string, MuteEntry> {
  const out: Record<string, MuteEntry> = {};
  const now = Date.now();
  for (const [k, e] of Object.entries(muted)) if (isMutedEntry(e, now)) out[toServerKey(k)] = e;
  return out;
}
function serializeKeys(rec: Record<string, true>): string[] {
  return Object.keys(rec).map(toServerKey);
}
function syncUiPrefs(patch: Partial<UiPrefs>) {
  if (!state.ready || state.offline) return;
  void api.saveUiPrefs(patch).catch(() => {});
}
function applyUiPrefs(u: UiPrefs) {
  const prefs: Prefs = {
    monospace: u.monospace,
    showEvents: u.showEvents,
    hideAnnounces: u.hideAnnounces,
    hideCustomFilters: u.hideCustomFilters ?? true,
    autoScroll: u.autoScroll ?? true,
    streamerMode: !!u.streamerMode,
    onboardingDismissed: !!u.onboardingDismissed,
    userListOpen: u.userListOpen,
    networkSort: u.networkSort,
    networkOrder: u.networkOrder,
  };
  const muted: Record<string, MuteEntry> = {};
  const now = Date.now();
  for (const [k, e] of Object.entries(u.muted ?? {})) {
    if (isMutedEntry(e, now)) muted[fromServerKey(k)] = e;
  }
  const keepUnread: Record<string, true> = {};
  for (const k of u.keepUnread ?? []) keepUnread[fromServerKey(k)] = true;
  const hidden: Record<string, true> = {};
  for (const k of u.hidden ?? []) hidden[fromServerKey(k)] = true;
  save(PREFS_KEY, prefs);
  save(MUTED_KEY, muted);
  save(KEEP_UNREAD_KEY, keepUnread);
  save(HIDDEN_KEY, hidden);
  scheduleMuteExpiry(muted);
  return { prefs, muted, keepUnread, hidden };
}
/** Like closeQuery, go to the status console when the server or another tab just hid the open chat. */
function leaveHidden(s: AppState, active: ActiveBuffer | null, hidden: Record<string, true>): ActiveBuffer | null {
  if (!active || isChannel(active.target) || active.target === STATUS) return active;
  const key = bufKey(active.networkId, active.target);
  return hidden[key] && !s.hidden[key] ? { networkId: active.networkId, target: STATUS } : active;
}
export function setPrefs(p: Partial<Prefs>) {
  let next!: Prefs;
  setState((s) => {
    next = { ...s.prefs, ...p };
    save(PREFS_KEY, next);
    return { prefs: next };
  });
  syncUiPrefs(p);
}
export function visibleUnread(
  prefs: Pick<Prefs, "hideAnnounces" | "hideCustomFilters">,
  b: Pick<BufferState, "unread" | "announceUnread" | "filteredUnread" | "filteredAnnounceUnread">,
): number {
  let hidden = 0;
  if (prefs.hideAnnounces) hidden += b.announceUnread ?? 0;
  else if (prefs.hideCustomFilters) hidden += b.filteredAnnounceUnread ?? 0;
  if (prefs.hideCustomFilters) hidden += b.filteredUnread ?? 0;
  return Math.max(0, b.unread - hidden);
}
const READ = { unread: 0, announceUnread: 0, filteredUnread: 0, filteredAnnounceUnread: 0, mentions: 0 };
export function setCustomFilters(f: CustomFilters) {
  setState((s) => (f.content === s.customFilters.content && f.count === s.customFilters.count ? {} : { customFilters: compileFilters(f) }));
}

const pendingMarkReads = new Map<string, { networkId: string; target: string; timer: ReturnType<typeof setTimeout> }>();
function scheduleMarkRead(networkId: string, target: string) {
  if (state.offline) return;
  const key = bufKey(networkId, target);
  if (pendingMarkReads.has(key)) return;
  const timer = setTimeout(() => {
    pendingMarkReads.delete(key);
    markRead(networkId, target);
  }, 400);
  pendingMarkReads.set(key, { networkId, target, timer });
}
function flushPendingMarkReads() {
  for (const [key, item] of pendingMarkReads) {
    clearTimeout(item.timer);
    pendingMarkReads.delete(key);
    markRead(item.networkId, item.target);
  }
}

export const setView = (view: View) => {
  flushPendingMarkReads();
  setState({ view, sidebarOpen: false });
};
export const setSidebarOpen = (sidebarOpen: boolean) => setState({ sidebarOpen });

export function openBuffer(networkId: string, target: string) {
  flushPendingMarkReads();
  const key = bufKey(networkId, target);
  let shouldMark = false;
  let unhid: Record<string, true> | null = null;
  setState((s) => {
    const hidden = { ...s.hidden };
    if (hidden[key]) {
      delete hidden[key];
      save(HIDDEN_KEY, hidden);
      unhid = hidden;
    }
    const ns = s.netStates[networkId];
    const existing = ns?.buffers.find((b) => b.target.toLowerCase() === target.toLowerCase());
    let netStates = s.netStates;
    if (existing && (existing.unread > 0 || existing.mentions > 0)) {
      shouldMark = true;
      netStates = {
        ...s.netStates,
        [networkId]: upsertBuffer(ns, networkId, { ...existing, ...READ }),
      };
    }
    return { view: "chat", active: { networkId, target }, sidebarOpen: false, hidden, netStates };
  });
  if (unhid) syncUiPrefs({ hidden: serializeKeys(unhid) });
  if (shouldMark) markRead(networkId, target);
}
export function closeQuery(networkId: string, target: string) {
  let nextHidden!: Record<string, true>;
  setState((s) => {
    nextHidden = { ...s.hidden, [bufKey(networkId, target)]: true as const };
    save(HIDDEN_KEY, nextHidden);
    const a = s.active;
    const was = a && a.networkId === networkId && a.target.toLowerCase() === target.toLowerCase();
    return { hidden: nextHidden, active: was ? { networkId, target: STATUS } : a };
  });
  syncUiPrefs({ hidden: serializeKeys(nextHidden) });
}
export function muteBuffer(networkId: string, target: string, preset: MutePreset = "forever") {
  const key = bufKey(networkId, target);
  const opt = MUTE_OPTIONS.find((o) => o.preset === preset) ?? MUTE_OPTIONS[MUTE_OPTIONS.length - 1];
  const entry: MuteEntry = { until: opt.ms ? Date.now() + opt.ms : null, preset: opt.preset };
  let nextMuted!: Record<string, MuteEntry>;
  setState((s) => {
    nextMuted = { ...s.muted, [key]: entry };
    save(MUTED_KEY, nextMuted);
    return { muted: nextMuted };
  });
  scheduleMuteExpiry(nextMuted);
  syncUiPrefs({ muted: serializeMuted(nextMuted) });
  markRead(networkId, target);
}
export function unmuteBuffer(networkId: string, target: string) {
  const key = bufKey(networkId, target);
  let nextMuted!: Record<string, MuteEntry>;
  setState((s) => {
    nextMuted = { ...s.muted };
    delete nextMuted[key];
    save(MUTED_KEY, nextMuted);
    return { muted: nextMuted };
  });
  scheduleMuteExpiry(nextMuted);
  syncUiPrefs({ muted: serializeMuted(nextMuted) });
  markRead(networkId, target);
}
export function toggleMute(networkId: string, target: string) {
  if (isMutedEntry(state.muted[bufKey(networkId, target)])) unmuteBuffer(networkId, target);
  else muteBuffer(networkId, target, "forever");
}
export function toggleKeepUnread(networkId: string, target: string) {
  const key = bufKey(networkId, target);
  let nextKeep!: Record<string, true>;
  setState((s) => {
    nextKeep = { ...s.keepUnread };
    if (nextKeep[key]) delete nextKeep[key];
    else nextKeep[key] = true;
    save(KEEP_UNREAD_KEY, nextKeep);
    return { keepUnread: nextKeep };
  });
  syncUiPrefs({ keepUnread: serializeKeys(nextKeep) });
}
export function markAllRead(): number {
  const toClear: { networkId: string; target: string }[] = [];
  setState((s) => {
    let changed = false;
    const netStates: Record<string, NetworkState> = { ...s.netStates };
    for (const [networkId, ns] of Object.entries(s.netStates)) {
      let netChanged = false;
      const buffers = ns.buffers.map((b) => {
        if ((b.unread > 0 || b.mentions > 0) && !s.keepUnread[bufKey(networkId, b.target)]) {
          toClear.push({ networkId, target: b.target });
          netChanged = true;
          return { ...b, ...READ };
        }
        return b;
      });
      if (netChanged) {
        netStates[networkId] = { ...ns, buffers };
        changed = true;
      }
    }
    return changed ? { netStates } : {};
  });
  for (const item of toClear) markRead(item.networkId, item.target);
  return toClear.length;
}

// ---------------------------------------------------------------- server events
function upsertBuffer(ns: NetworkState | undefined, networkId: string, b: BufferState): NetworkState {
  const base: NetworkState = ns ?? { networkId, status: "disconnected", nick: "", buffers: [] };
  const i = base.buffers.findIndex((x) => x.target.toLowerCase() === b.target.toLowerCase());
  const buffers = base.buffers.slice();
  if (i >= 0) buffers[i] = b;
  else buffers.push(b);
  return { ...base, buffers };
}

const EVENT_TYPES = new Set(["join", "part", "quit", "nick"]);
/** Lowercase names that the user has in saved messages, which custom filters never hide. The text stays stable for useStore. */
export function ownNicks(s: AppState, networkId: string): string {
  const net = s.networks.find((n) => n.id === networkId);
  return [...new Set([s.netStates[networkId]?.nick, net?.nick, net?.altNick])].filter(Boolean).join("\n").toLowerCase();
}
/** The active filters of a buffer. `visible` applies each of them on its own. */
export function messageFilter(s: Pick<AppState, "prefs" | "customFilters">, own: string, target: string) {
  const chan = isChannel(target);
  const hideAnnounces = chan && s.prefs.hideAnnounces;
  const hideEvents = !s.prefs.showEvents;
  const hideFiltered = chan && s.prefs.hideCustomFilters && s.customFilters.count > 0;
  const { rules } = s.customFilters;
  const nicks = own.split("\n");
  return {
    hideAnnounces,
    hideEvents,
    hideFiltered,
    any: hideAnnounces || hideEvents || hideFiltered,
    visible: (m: Message) =>
      !(hideEvents && EVENT_TYPES.has(m.type)) &&
      !(hideAnnounces && !m.isSearchReply && isXdccAnnounce(m)) &&
      !(hideFiltered && matchesCustomFilter(rules, m) && !nicks.includes(m.fromNick.toLowerCase())),
  };
}
const filterOf = (s: AppState, networkId: string, target: string) => messageFilter(s, ownNicks(s, networkId), target);

/** Archived messages have negative IDs. */
const saved = (list: Message[]) => (list.length && list[0].id < 0 ? list.filter((m) => m.id > 0) : list);
const withoutArchived = (messages: Record<string, Message[]>) =>
  Object.fromEntries(Object.entries(messages).map(([k, list]) => [k, saved(list)]));

/** Pages that the user asked for pass Infinity, because a cut would leave a gap to the archive. */
function mergeMessages(a: Message[], b: Message[], max = MAX_MESSAGES): Message[] {
  const seen = new Map<number, Message>();
  for (const m of a) seen.set(m.id, m);
  for (const m of b) seen.set(m.id, m);
  const out = [...seen.values()].sort((x, y) => x.id - y.id);
  return out.length > max ? out.slice(out.length - max) : out;
}

let initialised = false;
/** Counts clears per buffer so that older history responses can be dropped. */
const clears = new Map<string, number>();
/** The connection was lost: drop cached messages when the next snapshot arrives. */
let flushCaches = false;
/** Counts cache flushes so that older history responses can be dropped. */
let cacheEpoch = 0;
export function handleEvent(ev: ServerEvent) {
  switch (ev.type) {
    case "init_state": {
      reconnected = false;
      applyState(ev.data);
      break;
    }
    case "server_shutdown":
      goOffline("shutdown");
      break;
    case "network_state":
      setState((s) => {
        const patch: Partial<AppState> = { netStates: { ...s.netStates, [ev.data.networkId]: ev.data } };
        if (ev.data.status === "disconnected" && s.channelListCache[ev.data.networkId]) {
          const next = { ...s.channelListCache };
          delete next[ev.data.networkId];
          patch.channelListCache = next;
        }
        const a = s.active;
        if (
          a &&
          a.networkId === ev.data.networkId &&
          a.target !== STATUS &&
          !/^[#&+!]/.test(a.target) &&
          !ev.data.buffers.some((b) => b.target.toLowerCase() === a.target.toLowerCase())
        ) {
          patch.active = { networkId: ev.data.networkId, target: STATUS };
        }
        return patch;
      });
      break;
    case "channel_update": {
      const { networkId, ...rawBuf } = ev.data;
      let needsMarkRead = false;
      setState((s) => {
        const before = s.netStates[networkId]?.buffers.find((b) => b.target.toLowerCase() === rawBuf.target.toLowerCase());
        const isVisibleActive =
          s.view === "chat" &&
          !!s.active &&
          s.active.networkId === networkId &&
          s.active.target.toLowerCase() === rawBuf.target.toLowerCase() &&
          (typeof document === "undefined" || document.visibilityState === "visible");
        let buf = { ...rawBuf, users: rawBuf.users ?? before?.users ?? [] };
        if (isVisibleActive && (rawBuf.unread > 0 || rawBuf.mentions > 0)) {
          buf = { ...buf, ...READ };
          needsMarkRead = true;
        }
        const patch: Partial<AppState> = { netStates: { ...s.netStates, [networkId]: upsertBuffer(s.netStates[networkId], networkId, buf) } };
        const prompt = s.nickServPrompt;
        if (buf.joined && prompt?.networkId === networkId && prompt.channel?.toLowerCase() === buf.target.toLowerCase())
          patch.nickServPrompt = null;
        // we left (or were kicked from) the channel being viewed: fall back to the status console
        const a = s.active;
        if (before?.joined && !buf.joined && s.netStates[networkId]?.status === "connected" && a && a.networkId === networkId && a.target.toLowerCase() === buf.target.toLowerCase() && /^[#&+!]/.test(buf.target))
          patch.active = { networkId, target: STATUS };
        const f = s.focusRequest;
        if (f && f.networkId === networkId && f.target.toLowerCase() === buf.target.toLowerCase()) {
          patch.focusRequest = null;
          patch.active = { networkId, target: buf.target };
          patch.view = "chat";
        }
        return patch;
      });
      if (needsMarkRead) scheduleMarkRead(networkId, rawBuf.target);
      break;
    }
    case "users_update": {
      const { networkId, target, users } = ev.data;
      setState((s) => {
        const ns = s.netStates[networkId];
        if (!ns) return {};
        return {
          netStates: {
            ...s.netStates,
            [networkId]: {
              ...ns,
              buffers: ns.buffers.map((b) => (b.target.toLowerCase() === target.toLowerCase() ? { ...b, users } : b)),
            },
          },
        };
      });
      break;
    }
    case "message": {
      const m = ev.data;
      const key = bufKey(m.networkId, m.target);
      let unhid: Record<string, true> | null = null;
      setState((s) => {
        const list = s.messages[key] || [];
        if (list.length && list[list.length - 1].id >= m.id) return {};
        let next = [...list, m];
        const patch: Partial<AppState> = {};
        if (next.length > MAX_MESSAGES) {
          // A burst of hidden live traffic must not evict the entire visible page.
          const filter = filterOf(s, m.networkId, m.target);
          if (filter.any) next = next.filter(filter.visible);
          // Never cut below the page that the user scrolled up to.
          const expanded = key === visibleKey(s) && (list.length > MAX_MESSAGES || list[0].id < 0);
          if (next.length > (expanded ? MAX_VIEWED : MAX_MESSAGES)) {
            const { [key]: _, ...archive } = s.archive;
            patch.archive = archive;
            next = saved(next);
            // The server still has the rows that are cut here.
            if (next.length > MAX_MESSAGES && s.history[key]) patch.history = { ...s.history, [key]: { ...s.history[key], more: true } };
            next = next.slice(-MAX_MESSAGES);
          }
        }
        patch.messages = { ...s.messages, [key]: next };
        const late = m.type === "notice" && !isChannel(m.target) && isTransferCompleted(m.text);
        if (s.hidden[key] && !late) {
          const hidden = { ...s.hidden };
          delete hidden[key];
          save(HIDDEN_KEY, hidden);
          patch.hidden = hidden;
          unhid = hidden;
        }
        return patch;
      });
      if (unhid) syncUiPrefs({ hidden: serializeKeys(unhid) });
      break;
    }
    case "cleared": {
      const key = bufKey(ev.data.networkId, ev.data.target);
      clears.set(key, (clears.get(key) ?? 0) + 1);
      setState((s) => {
        const { [key]: _, ...lastReadIds } = s.lastReadIds;
        const { [key]: __, ...archive } = s.archive;
        save(LAST_READ_KEY, lastReadIds);
        return {
          messages: { ...s.messages, [key]: [] },
          history: { ...s.history, [key]: { loaded: true, loading: false, more: false } },
          archive,
          lastReadIds,
          visitReadMarker: s.visitReadMarker?.key === key ? null : s.visitReadMarker,
        };
      });
      break;
    }
    case "alerts_sync":
      setState({ alerts: ev.data });
      break;
    case "alert_update":
      setState((s) => ({
        alerts: [ev.data, ...s.alerts.filter((a) => a.id !== ev.data.id)]
          .sort((a, b) => b.updatedAt - a.updatedAt),
      }));
      break;
    case "transfer_update":
      setState((s) => {
        const i = s.transfers.findIndex((t) => t.id === ev.data.id);
        const transfers = s.transfers.slice();
        if (i >= 0) transfers[i] = ev.data;
        else transfers.push(ev.data);
        return { transfers };
      });
      break;
    case "transfer_removed":
      setState((s) => ({ transfers: s.transfers.filter((t) => t.id !== ev.data) }));
      break;
    case "pending_offer":
      if (state.view !== "downloads") toast("info", "Review the incoming DCC offer in Downloads.");
      setState((s) => ({ offers: [...s.offers.filter((o) => o.id !== ev.data.id), ev.data] }));
      break;
    case "offer_removed":
      setState((s) => ({ offers: s.offers.filter((o) => o.id !== ev.data) }));
      break;
    case "nickserv_prompt":
      setState({ nickServPrompt: ev.data });
      break;
    case "settings_update":
      setState({ settings: ev.data });
      break;
    case "ui_prefs_update":
      setState((s) => {
        const patch = applyUiPrefs(ev.data);
        return { ...patch, active: leaveHidden(s, s.active, patch.hidden) };
      });
      break;
    case "custom_filters_update":
      setCustomFilters(ev.data);
      break;
    case "messages_masked":
      setState((s) => {
        const next = { ...s.messages };
        for (const u of ev.data) {
          const key = bufKey(u.networkId, u.target);
          const list = next[key];
          if (!list) continue;
          next[key] = list.map((m) => (m.id === u.id ? { ...m, text: u.text } : m));
        }
        return { messages: next };
      });
      break;
    case "channel_list":
      setState((s) => ({
        channelList: ev.data,
        ...(ev.data.status === "done"
          ? { channelListCache: { ...s.channelListCache, [ev.data.networkId]: ev.data.channels } }
          : {}),
      }));
      break;
    case "error":
      toast("error", ev.data);
      break;
  }
}

function applyState(d: State) {
  const flush = flushCaches;
  flushCaches = false;
  if (flush) {
    clears.clear();
    cacheEpoch++;
  }
  let migrateLocal: Partial<UiPrefs> | null = null;
  setState((s) => {
    const netStates: Record<string, NetworkState> = {};
    for (const n of d.states) netStates[n.networkId] = n;
    let active = s.active;
    if (active && !d.networks.some((n) => n.id === active!.networkId)) active = null;
    if (!active && d.networks.length) active = { networkId: d.networks[0].id, target: STATUS };
    let uiPatch: Partial<AppState> = {};
    if (d.uiPrefs) {
      if (d.uiPrefsInitialized === false && hasLocalUiData()) {
        migrateLocal = {
          ...s.prefs,
          muted: serializeMuted(s.muted),
          keepUnread: serializeKeys(s.keepUnread),
          hidden: serializeKeys(s.hidden),
        };
      } else {
        const prefs = applyUiPrefs(d.uiPrefs);
        uiPatch = prefs;
        active = leaveHidden(s, active, prefs.hidden);
      }
    }
    return {
      ready: true,
      ...ONLINE,
      requestRules: d.requestRules ?? [],
      customFilters: compileFilters(d.customFilters ?? NO_FILTERS),
      networks: d.networks,
      nickServModal: s.nickServModal && netStates[s.nickServModal.networkId] ? s.nickServModal : null,
      nickServPrompt: s.nickServPrompt && netStates[s.nickServPrompt.networkId] ? s.nickServPrompt : null,
      netStates,
      alerts: d.alerts,
      transfers: d.transfers,
      offers: d.offers,
      settings: d.settings,
      active,
      ...uiPatch,
      // re-sync history on (re)connect so nothing is missed while offline
      history: initialised ? Object.fromEntries(Object.entries(s.history).map(([k, h]) => [k, { ...h, loaded: false }])) : s.history,
      archive: {},
      messages: withoutArchived(s.messages),
      ...(flush ? { messages: {}, history: {}, channelListCache: {} } : {}),
    };
  });
  initialised = true;
  if (migrateLocal) void api.saveUiPrefs(migrateLocal).catch(() => {});
}

// ---------------------------------------------------------------- history
export async function loadHistory(networkId: string, target: string, older = false) {
  if (state.offline) return;
  const key = bufKey(networkId, target);
  const h = state.history[key];
  if (h?.loading || (!older && h?.loaded)) return;
  setState((s) => ({ history: { ...s.history, [key]: { loaded: h?.loaded ?? false, more: h?.more ?? true, loading: true } } }));
  const existing = state.messages[key] || [];
  const before = older ? saved(existing)[0]?.id : undefined;
  const limit = 100;
  const cleared = clears.get(key);
  const epoch = cacheEpoch;
  const outdated = () => epoch !== cacheEpoch || clears.get(key) !== cleared;
  try {
    const { hideAnnounces, hideEvents, hideFiltered, visible } = filterOf(state, networkId, target);
    const rows = await api.messages(networkId, target, before, limit, { hideAnnounces, hideEvents, hideFiltered });
    // The buffer was cleared while loading: live events already show what is left.
    // After a cache flush, a new request replaces this one.
    if (outdated()) return;
    // Start a fresh cursor after a filter change, preserving newer live messages.
    // Hidden live rows must not crowd visible history out of the bounded cache.
    const newest = !older && !h ? rows.at(-1)?.id : undefined;
    const retained = (state.messages[key] || []).filter(
      (m) => (newest === undefined || m.id > newest) && visible(m),
    );
    setState((s) => ({
      messages: { ...s.messages, [key]: mergeMessages(retained, rows, older ? Infinity : MAX_MESSAGES) },
      history: {
        ...s.history,
        [key]: { loaded: true, loading: false, more: older || !s.history[key]?.loaded ? rows.length >= limit : (s.history[key]?.more ?? false) },
      },
    }));
  } catch (e) {
    if (outdated()) return;
    setState((s) => ({ history: { ...s.history, [key]: { loaded: !!h?.loaded, more: h?.more ?? true, loading: false } } }));
    // With the connection lost, the offline banner reports the problem.
    if (state.offline || state.ws === "closed") return;
    if (!(e instanceof ApiError && e.status === 401)) toast("error", errText(e));
  }
}

export function setArchiveBookmark(networkId: string, target: string, bookmark: ArchiveBookmark) {
  const key = bufKey(networkId, target);
  const previous = state.archiveBookmarks[key];
  const archiveBookmarks = { ...state.archiveBookmarks, [key]: bookmark };
  save(BOOKMARKS_KEY, archiveBookmarks);
  setState({ archiveBookmarks });
  if (bookmark.tier === "live" && previous && previous.tier !== "live" && !state.archive[key]?.opened.length) {
    void api.unloadArchive(networkId, target).catch(() => {});
  }
}

export function clearArchiveBookmark(networkId: string, target: string) {
  const key = bufKey(networkId, target);
  const { [key]: _, ...archiveBookmarks } = state.archiveBookmarks;
  save(BOOKMARKS_KEY, archiveBookmarks);
  setState({ archiveBookmarks });
  if (!state.archive[key]?.opened.length) unloadArchive(networkId, target);
}

export function unloadArchive(networkId: string, target: string) {
  const key = bufKey(networkId, target);
  // Replacing the entry also invalidates any page still in flight.
  const { [key]: _, ...archive } = state.archive;
  setState({ archive, messages: { ...state.messages, [key]: saved(state.messages[key] ?? []) } });
  const tier = state.archiveBookmarks[key]?.tier;
  if (tier !== "txt" && tier !== "gz") void api.unloadArchive(networkId, target).catch(() => {});
}

/** The next archive file that the user can choose to load. */
export function nextArchive(a: ArchiveState | undefined): number | undefined {
  const last = a?.opened.at(-1);
  if (!a || last?.hasMore) return undefined;
  if (!last && a.info.hasTxt) return 0;
  return a.info.deepArchives?.find((d) => d.index > (last?.index ?? 0))?.index;
}

/** Look for archives, unless some are already open. */
export async function loadArchiveInfo(networkId: string, target: string) {
  const key = bufKey(networkId, target);
  const before = state.archive[key];
  if (state.offline || before?.loading || before?.opened.length) return;
  const cleared = clears.get(key);
  const epoch = cacheEpoch;
  // Without an answer there is nothing to offer. The next visit asks again.
  const info = await api.archiveInfo(networkId, target).catch((): ArchiveInfo => ({ hasTxt: false, txtBytes: 0, deepArchives: [] }));
  if (epoch !== cacheEpoch || clears.get(key) !== cleared || state.archive[key] !== before) return;
  setState((s) => ({ archive: { ...s.archive, [key]: { info, opened: [], loading: false, failed: false } } }));
}

/** Archived lines have whole seconds and no formatting codes. */
const lineKey = (m: Message) => `${Math.floor(m.timestamp / 1000)} ${m.fromNick} ${stripFormat(m.text)}`;

/** Jump directly to a page with context on both sides, even before SQLite history is exhausted. */
export async function jumpToArchiveBookmark(networkId: string, target: string): Promise<number | undefined> {
  const key = bufKey(networkId, target);
  const mark = state.archiveBookmarks[key];
  const before = state.archive[key];
  if (!mark || mark.tier === "live" || state.offline || before?.loading) return;
  const list = state.messages[key] ?? [];
  const matches = (m: Message) => m.timestamp === mark.timestamp && m.text.startsWith(mark.preview);
  const ageDifference = (m: Message) => Math.abs(m.timestamp - mark.timestamp);
  if (list.some((m) => m.id === mark.messageId && matches(m))) return mark.messageId;

  const pending: ArchiveState = {
    info: before?.info ?? { hasTxt: false, txtBytes: 0, deepArchives: [] },
    opened: before?.opened ?? [], loading: true, failed: false,
  };
  setState((s) => ({ archive: { ...s.archive, [key]: pending } }));
  const outdated = () => state.archive[key] !== pending;
  try {
    let index = mark.tier === "txt" ? 0 : mark.index;
    let offset = Math.max(0, mark.offset - 50);
    let page = await api.archiveMessages(networkId, target, index, offset);
    if (outdated()) return;
    // Appends shift offsets, but preserve IDs. Clamp to the oldest page after truncation.
    const end = page.messages.at(-1);
    const distance = end ? end.id + offset - mark.messageId : page.totalLines - 1;
    const adjusted = Math.max(0, Math.min(distance, page.totalLines - 1) - 50);
    if (adjusted !== offset && page.totalLines > 0) {
      offset = adjusted;
      page = await api.archiveMessages(networkId, target, index, offset);
      if (outdated()) return;
    }
    const info = before?.generation === page.generation ? before.info : await api.archiveInfo(networkId, target).catch(() => pending.info);
    if (outdated()) return;
    // Rotation changes the file index and IDs. A compressed file keeps its line offsets.
    const nearest = (rows: Message[]) => Math.min(...rows.map(ageDifference));
    for (const candidate of info.deepArchives) {
      if (page.messages.some(matches)) break;
      if (candidate.index <= index) continue;
      const from = Math.max(0, mark.offset - 50);
      const rotated = await api.archiveMessages(networkId, target, candidate.index, from);
      if (outdated()) return;
      if (rotated.messages.some(matches) || nearest(rotated.messages) < nearest(page.messages)) {
        index = candidate.index;
        page = rotated;
        offset = from;
      }
      // A file that ends before the bookmark cannot have moved further back.
      if (rotated.messages.length && rotated.messages.at(-1)!.timestamp < mark.timestamp) break;
    }
    const held = new Set(saved(list).map(lineKey));
    const { visible } = filterOf(state, networkId, target);
    const rows = page.messages.filter((m) => !held.has(lineKey(m)) && visible(m));
    if (!rows.length) throw new Error("No visible messages near this archive bookmark.");
    const exact = rows.find((m) => m.id === mark.messageId && matches(m)) ?? rows.find(matches);
    const closest = exact ?? rows.reduce((a, b) => ageDifference(a) <= ageDifference(b) ? a : b);
    const file: OpenArchive = {
      index,
      offset: page.nextOffset,
      hasMore: page.hasMore,
      endId: page.messages.at(-1)!.id + offset,
      label: page.label,
      newerOffset: offset,
    };
    setState((s) => ({
      archive: { ...s.archive, [key]: { info, generation: page.generation, opened: [file], loading: false, failed: false } },
      messages: { ...s.messages, [key]: mergeMessages(rows, saved(s.messages[key] ?? []), Infinity) },
    }));
    if (!exact) toast("info", "Archive changed. Showing the nearest visible message.");
    return closest.id;
  } catch (e) {
    if (outdated()) return;
    const { [key]: _, ...others } = state.archive;
    setState({ archive: before ? { ...others, [key]: before } : others });
    if (!state.offline && !(e instanceof ApiError && e.status === 401)) toast("error", errText(e));
  }
}

/** Only an explicit unlock can open another file. A bookmark can also page towards live messages. */
export async function loadArchive(networkId: string, target: string, direction: "older" | "newer" | "unlock" = "older") {
  const key = bufKey(networkId, target);
  const a = state.archive[key];
  if (!a || a.loading || state.offline) return;
  const newer = direction === "newer";
  let file = newer ? a.opened[0] : a.opened.at(-1);
  let opened = newer ? a.opened.slice(1) : a.opened.slice(0, -1);
  if (newer) {
    if (!file?.newerOffset) return;
  } else if (!file?.hasMore) {
    const index = direction === "unlock" ? nextArchive(a) : undefined;
    if (index === undefined) return;
    file = { index, offset: 0, hasMore: true, endId: -Infinity, label: "", newerOffset: 0 };
    opened = a.opened;
  }
  const pending: ArchiveState = { ...a, loading: true, failed: false };
  setState((s) => ({ archive: { ...s.archive, [key]: pending } }));
  // Every reset replaces or removes this entry.
  const outdated = () => state.archive[key] !== pending;
  const update = (archive: ArchiveState | undefined, messages: (list: Message[]) => Message[]) =>
    setState((s) => {
      const { [key]: _, ...others } = s.archive;
      return { archive: archive ? { ...others, [key]: archive } : others, messages: { ...s.messages, [key]: messages(s.messages[key] || []) } };
    });
  try {
    const list = state.messages[key] || [];
    // Messages can have moved to the archive after they were loaded here.
    const held = new Set(saved(list).map(lineKey));
    const { visible } = filterOf(state, networkId, target);
    let { offset, hasMore, endId, label, newerOffset } = file;
    let { generation, info } = a;
    let oldest = list[0]?.id < 0 ? list[0].id : 0;
    let rows: Message[] = [];
    // Continue past pages without a visible message. They would not move the viewport.
    for (let limit = 100; (newer ? newerOffset > 0 : hasMore) && !rows.length; limit = 500) {
      const from = newer ? Math.max(0, newerOffset - limit) : offset;
      const page = await api.archiveMessages(networkId, target, file.index, from, newer ? newerOffset - from : limit);
      if (outdated()) return;
      if (generation !== undefined && page.generation !== generation) {
        update(undefined, saved);
        toast("info", "The archive files were rotated. Load them again.");
        return;
      }
      generation = page.generation;
      label = page.label;
      const last = page.messages.at(-1);
      const appended = last && Number.isFinite(endId) ? last.id + from - endId : 0;
      if (last) endId = last.id + from;
      // Lines appended meanwhile shift both offsets. Retry a newer page to avoid gaps.
      if (newerOffset) newerOffset += appended;
      if (newer) {
        offset += appended;
        if (appended > 0) continue;
        newerOffset = from;
      } else {
        hasMore = page.hasMore && page.nextOffset > offset;
        offset = page.nextOffset;
      }
      rows = page.messages.filter((m) => (newer || m.id < oldest) && !held.has(lineKey(m)) && visible(m));
      oldest = Math.min(oldest, page.messages[0]?.id ?? oldest);
    }
    if (!newer && !hasMore) {
      // A rotation can have added files since the last look.
      info = await api.archiveInfo(networkId, target).catch(() => info);
      if (outdated()) return;
    }
    const updated = { ...file, offset, hasMore, endId, label, newerOffset };
    update(
      { info, generation, loading: false, failed: false, opened: newer ? [updated, ...opened] : [...opened, updated] },
      (current) => mergeMessages(rows, current, Infinity),
    );
  } catch (e) {
    if (outdated()) return;
    setState((s) => ({ archive: { ...s.archive, [key]: { ...a, failed: true } } }));
    if (state.offline || state.ws === "closed") return;
    if (!(e instanceof ApiError && e.status === 401)) toast("error", errText(e));
  }
}

// ---------------------------------------------------------------- websocket
const OFFLINE_POLL_MS = 10_000;
const ONLINE = { offline: false, offlineReason: null, offlineChecking: false } as const;
let socket: WebSocket | null = null;
let retryTimer: ReturnType<typeof setTimeout> | undefined;
/** A quick reconnect was already tried since the last snapshot. */
let reconnected = false;
/** Changes whenever a pending server check is superseded. */
let checkId = 0;

export function startConnection() {
  clearTimeout(retryTimer);
  if (socket && socket.readyState <= 1) return;
  setState({ ws: "connecting" });
  let ws: WebSocket;
  try {
    ws = new WebSocket(wsUrl());
  } catch {
    scheduleReconnect();
    return;
  }
  // Events of a socket that was replaced or closed on purpose are ignored.
  socket = ws;
  ws.onopen = () => {
    if (socket === ws) setState({ ws: "open", authRequired: false });
  };
  ws.onmessage = (e) => {
    if (socket !== ws) return;
    try {
      handleEvent(JSON.parse(e.data as string) as ServerEvent);
    } catch {
      /* ignore malformed frame */
    }
  };
  ws.onclose = (e) => {
    if (socket !== ws) return;
    if (e.code === 1001) {
      goOffline("shutdown");
      return;
    }
    socket = null;
    flushCaches = true;
    setState({ ws: "closed" });
    void checkServer(true);
  };
  ws.onerror = () => ws.close();
}
/** Reconnect soon after the first failure, then at the calm polling pace. */
function scheduleReconnect() {
  clearTimeout(retryTimer);
  setState({ ws: "closed", offlineChecking: false });
  retryTimer = setTimeout(startConnection, reconnected || state.offline ? OFFLINE_POLL_MS : 1000);
  reconnected = true;
}
/** Drop the connection and poll /healthz until the server is back. */
function goOffline(reason: "shutdown" | "disconnected") {
  disconnect();
  flushCaches = true;
  setState((s) => ({
    ws: "closed",
    offline: true,
    offlineReason: reason === "shutdown" ? reason : (s.offlineReason ?? reason),
    offlineChecking: false,
  }));
  retryTimer = setTimeout(() => void checkServer(), OFFLINE_POLL_MS);
}
/** `probeAuth`: a rejected upgrade gives no status code, so ask REST to detect a 401. */
async function checkServer(probeAuth = false) {
  clearTimeout(retryTimer);
  const id = ++checkId;
  if (state.offline) setState({ offlineChecking: true });
  const up = await api.healthz();
  if (id !== checkId) return;
  if (!up) return goOffline("disconnected");
  if (!state.ready) return bootstrap();
  if (!probeAuth) return startConnection();
  try {
    await api.state();
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) return; // handler shows login
  }
  if (id === checkId) scheduleReconnect();
}
/** Check right now instead of waiting for the next poll. */
export async function retryNow() {
  if (state.offline && !state.offlineChecking) await checkServer();
}
function disconnect() {
  checkId++;
  clearTimeout(retryTimer);
  for (const item of pendingMarkReads.values()) clearTimeout(item.timer);
  pendingMarkReads.clear();
  const ws = socket;
  socket = null;
  ws?.close();
}
export function stopConnection() {
  disconnect();
  setState({ ws: "closed" });
}

setUnauthorizedHandler((usernameRequired) => {
  if (!state.authRequired || state.authUsernameRequired !== usernameRequired) {
    stopConnection();
    setState({ authRequired: true, authUsernameRequired: usernameRequired, ws: "closed", ...ONLINE });
  }
});

/** Called by the login modal. Resolves true when the credentials were accepted. */
export async function login(password: string, username = ""): Promise<boolean> {
  const token = state.authUsernameRequired || username ? `${username}:${password}` : password;
  setToken(token);
  try {
    const d = await api.state();
    applyState(d);
    setState({ authRequired: false });
    startConnection();
    return true;
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) {
      setToken("");
      return false;
    }
    throw e;
  }
}
export function logout() {
  setToken("");
  stopConnection();
  setState({ authRequired: true, ready: false, ws: "closed", ...ONLINE });
}
export const hasToken = () => !!getToken();

export async function bootstrap() {
  try {
    applyState(await api.state());
    startConnection();
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) return; // login modal
    // The server answered but refused the request, so waiting may not help.
    if (e instanceof ApiError && e.status < 500) toast("error", "Cannot load state: " + errText(e));
    goOffline("disconnected");
  }
}

// ---------------------------------------------------------------- actions
export function markRead(networkId: string, target: string) {
  if (state.offline) return;
  if (socket && socket.readyState === 1) socket.send(JSON.stringify({ type: "mark_read", networkId, target }));
  else void api.read(networkId, target).catch(() => {});
}

/** Send chat text or a slash command. Returns true on success. */
export async function sendText(networkId: string, target: string, text: string): Promise<boolean> {
  try {
    await api.send(networkId, target, text);
    return true;
  } catch (e) {
    if (!(e instanceof ApiError && e.status === 401)) toast("error", errText(e));
    return false;
  }
}

const messageCount = (n: number) => `${n} message${n === 1 ? "" : "s"}`;
export async function exportChatlog(networkId: string, target: string) {
  const r = await guard(api.exportChatlog(networkId, target));
  if (!r) return;
  if (r.filename) toast("success", `Exported ${messageCount(r.messageCount)} to ${r.filename}`);
  else toast("info", "No messages to export");
}
export async function clearChat(networkId: string, target: string) {
  const r = await guard(api.clearChat(networkId, target));
  if (r) toast("success", r.exported ? `Chat cleared (exported to ${r.filename})` : "Chat cleared");
}

export function openNickServ(networkId: string) {
  const prompt = state.nickServPrompt;
  setState({
    nickServModal: prompt?.networkId === networkId ? prompt : { networkId },
    sidebarOpen: false,
  });
}

export function openFirstRun() {
  setState({ firstRunOpen: true, sidebarOpen: false });
}
export function closeFirstRun() {
  setState({ firstRunOpen: false });
}
export async function resetAll(): Promise<boolean> {
  try {
    await api.resetServer();
    try {
      localStorage.removeItem(PREFS_KEY);
      localStorage.removeItem(MUTED_KEY);
      localStorage.removeItem(KEEP_UNREAD_KEY);
      localStorage.removeItem(HIDDEN_KEY);
      localStorage.removeItem(LAST_READ_KEY);
      localStorage.removeItem(BOOKMARKS_KEY);
    } catch {
      /* ignore */
    }
    setState({
      view: "chat",
      active: null,
      messages: {},
      history: {},
      archive: {},
      archiveBookmarks: {},
      hidden: {},
      muted: {},
      keepUnread: {},
      lastReadIds: {},
      visitReadMarker: null,
      channelList: null,
      channelListCache: {},
      nickServModal: null,
      nickServPrompt: null,
      firstRunOpen: true,
      prefs: {
        monospace: DEFAULT_UI_PREFS.monospace,
        showEvents: DEFAULT_UI_PREFS.showEvents,
        hideAnnounces: DEFAULT_UI_PREFS.hideAnnounces,
        hideCustomFilters: DEFAULT_UI_PREFS.hideCustomFilters,
        autoScroll: DEFAULT_UI_PREFS.autoScroll,
        streamerMode: DEFAULT_UI_PREFS.streamerMode,
        onboardingDismissed: false,
        userListOpen: DEFAULT_UI_PREFS.userListOpen,
        networkSort: DEFAULT_UI_PREFS.networkSort,
        networkOrder: [],
      },
    });
    const fresh = await api.state();
    applyState(fresh);
    toast("success", "Reset complete — welcome back!");
    return true;
  } catch (e) {
    if (!(e instanceof ApiError && e.status === 401)) toast("error", errText(e));
    return false;
  }
}

export function openChannelList(networkId: string) {
  const cached = state.channelListCache[networkId];
  if (cached) {
    setState({ channelList: { networkId, status: "done", channels: cached }, sidebarOpen: false });
    return;
  }
  setState({ sidebarOpen: false });
  void sendText(networkId, STATUS, "/list");
}

export function closeChannelList() {
  setState({ channelList: null });
}

export async function refreshRequestRules(signal?: AbortSignal) {
  try {
    const { rules } = await api.requestRules();
    if (!signal?.aborted && Array.isArray(rules)) setState({ requestRules: rules });
  } catch {
    // Keep the last known rules if the server is unavailable.
  }
}

export async function confirmDownloads(items: DuplicateCheckRequest[]): Promise<boolean> {
  if (!items.length) return true;
  const results: DuplicateCheckResult[] = await api.checkDuplicate(items).catch(() => []);
  const matches = results.filter((result) => result?.duplicate === true);
  if (!matches.length) return true;
  return new Promise((resolve) => {
    setState({ duplicatePrompts: [...getState().duplicatePrompts, { matches, resolve }] });
  });
}

export function answerDuplicatePrompt(confirmed: boolean) {
  const [prompt, ...rest] = getState().duplicatePrompts;
  if (!prompt) return;
  setState({ duplicatePrompts: rest });
  prompt.resolve(confirmed);
}

/** The command that requests a pack in the channel of its rule. */
export function channelRequestCommand(rule: ChannelRequestRule, pack: { bot: string; packNumber: number; filename?: string }, preferSslDcc?: boolean) {
  const ssl = shouldUseChannelRequestSsl(rule, pack.bot, preferSslDcc);
  return {
    prefix: ssl ? rule.sslCommandPrefix! : rule.commandPrefix,
    command: formatChannelRequestCommand(rule, pack, { ssl }),
  };
}

/** Requests a pack in the channel of its rule. Returns whether the command was sent. */
export async function sendChannelRequest(rule: ChannelRequestRule, pack: { networkId?: string; host?: string; bot: string; packNumber: number; filename?: string }): Promise<boolean> {
  const { bot, packNumber } = pack;
  const filename = pack.filename || undefined;
  const nets = getState().networks;
  const net = nets.find((n) => n.id === pack.networkId) ?? nets.find((n) => n.host.toLowerCase() === pack.host?.toLowerCase());
  const networkId = net?.id ?? pack.networkId;
  if (!(await confirmDownloads([{ networkId: networkId ?? "", bot, packNumber, filename }]))) return false;
  const { prefix, command } = channelRequestCommand(rule, pack, getState().settings?.preferSslDcc);
  const res = await guard(api.channelRequest({ networkId, host: pack.host, requestChannel: rule.requestChannel, command, bot, packNumber, filename }));
  if (!res) return false;
  toast("success", `Sent ${prefix} in ${res.channel}`);
  return true;
}

export function requestFocus(networkId: string, target: string) {
  // Already known (e.g. re-joining a joined channel, reopening a query): switch right away.
  const known = state.netStates[networkId]?.buffers.find((b) => b.target.toLowerCase() === target.toLowerCase());
  if (known && (known.joined || !/^[#&+!]/.test(target))) {
    openBuffer(networkId, known.target);
    return;
  }
  setState({ focusRequest: { networkId, target } });
  // give up after a while so a failed /join does not hijack a later update
  setTimeout(() => {
    const f = state.focusRequest;
    if (f && f.networkId === networkId && f.target === target) setState({ focusRequest: null });
  }, 10000);
}
