import { useSyncExternalStore } from "react";
import {
  DEFAULT_UI_PREFS,
  type Alert,
  type BufferState,
  type ChannelListItem,
  type ChannelRequestRule,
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
export interface ChannelRequestHelperState {
  rule: ChannelRequestRule;
  networkId?: string;
  host: string;
  channel: string;
  bot: string;
  packNumber: number;
  filename?: string;
  fallbackQueue?: () => Promise<void>;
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
  view: View;
  active: ActiveBuffer | null;
  hidden: Record<string, true>;
  muted: Record<string, MuteEntry>;
  keepUnread: Record<string, true>;
  toasts: Toast[];
  sidebarOpen: boolean;
  prefs: Prefs;
  focusRequest: ActiveBuffer | null;
  firstRunOpen: boolean;
  channelList: Events["channel_list"] | null;
  channelListCache: Record<string, ChannelListItem[]>;
  channelRequestHelper: ChannelRequestHelperState | null;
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
const PREFS_KEY = "webircchat.prefs";
const HIDDEN_KEY = "webircchat.hidden";
const MUTED_KEY = "webircchat.muted";
const KEEP_UNREAD_KEY = "webircchat.keepUnread";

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

let state: AppState = {
  ready: false,
  ws: "connecting",
  offline: false,
  offlineReason: null,
  offlineChecking: false,
  authRequired: false,
  authUsernameRequired: false,
  requestRules: [],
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
  view: "chat",
  active: null,
  hidden: load<Record<string, true>>(HIDDEN_KEY, {}),
  muted: loadMuted(),
  keepUnread: load<Record<string, true>>(KEEP_UNREAD_KEY, {}),
  toasts: [],
  sidebarOpen: false,
  prefs: load<Prefs>(PREFS_KEY, {
    monospace: DEFAULT_UI_PREFS.monospace,
    showEvents: DEFAULT_UI_PREFS.showEvents,
    hideAnnounces: DEFAULT_UI_PREFS.hideAnnounces,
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
  channelRequestHelper: null,
};
const listeners = new Set<() => void>();
export const getState = () => state;
export function setState(patch: Partial<AppState> | ((s: AppState) => Partial<AppState>)) {
  const next = typeof patch === "function" ? patch(state) : patch;
  state = { ...state, ...next };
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
  hideAnnounces: boolean,
  b: Pick<BufferState, "unread" | "announceUnread">,
): number {
  if (!b.unread) return 0;
  return hideAnnounces ? Math.max(0, b.unread - (b.announceUnread ?? 0)) : b.unread;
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
        [networkId]: upsertBuffer(ns, networkId, { ...existing, unread: 0, announceUnread: 0, mentions: 0 }),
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
          return { ...b, unread: 0, announceUnread: 0, mentions: 0 };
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

function mergeMessages(a: Message[], b: Message[]): Message[] {
  const seen = new Map<number, Message>();
  for (const m of a) seen.set(m.id, m);
  for (const m of b) seen.set(m.id, m);
  const out = [...seen.values()].sort((x, y) => x.id - y.id);
  return out.length > MAX_MESSAGES ? out.slice(out.length - MAX_MESSAGES) : out;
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
          buf = { ...buf, unread: 0, announceUnread: 0, mentions: 0 };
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
        const next = list.length >= MAX_MESSAGES ? [...list.slice(list.length - MAX_MESSAGES + 1), m] : [...list, m];
        const patch: Partial<AppState> = { messages: { ...s.messages, [key]: next } };
        if (s.hidden[key]) {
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
      setState((s) => ({
        messages: { ...s.messages, [key]: [] },
        history: { ...s.history, [key]: { loaded: true, loading: false, more: false } },
      }));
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
      setState(applyUiPrefs(ev.data));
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
        uiPatch = applyUiPrefs(d.uiPrefs);
      }
    }
    return {
      ready: true,
      ...ONLINE,
      requestRules: d.requestRules ?? [],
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
  const before = older && existing.length ? existing[0].id : undefined;
  const limit = 100;
  const cleared = clears.get(key);
  const epoch = cacheEpoch;
  const outdated = () => epoch !== cacheEpoch || clears.get(key) !== cleared;
  try {
    const rows = await api.messages(networkId, target, before, limit);
    // The buffer was cleared while loading: live events already show what is left.
    // After a cache flush, a new request replaces this one.
    if (outdated()) return;
    setState((s) => ({
      messages: { ...s.messages, [key]: mergeMessages(s.messages[key] || [], rows) },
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
    } catch {
      /* ignore */
    }
    setState({
      view: "chat",
      active: null,
      messages: {},
      history: {},
      hidden: {},
      muted: {},
      keepUnread: {},
      channelList: null,
      channelListCache: {},
      nickServModal: null,
      nickServPrompt: null,
      firstRunOpen: true,
      prefs: {
        monospace: DEFAULT_UI_PREFS.monospace,
        showEvents: DEFAULT_UI_PREFS.showEvents,
        hideAnnounces: DEFAULT_UI_PREFS.hideAnnounces,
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

export function openChannelRequestHelper(helper: ChannelRequestHelperState) {
  setState({ channelRequestHelper: helper });
}

export function closeChannelRequestHelper() {
  setState({ channelRequestHelper: null });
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
