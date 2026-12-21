import { useSyncExternalStore } from "react";
import type {
  Alert,
  BufferState,
  ChannelListItem,
  Message,
  NetworkState,
  PendingDccOffer,
  PublicNetwork,
  ServerEvent,
  PublicSettings,
  Events,
  State,
  Transfer,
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
  userListOpen: boolean;
  networkSort: "alpha" | "manual";
  networkOrder: string[];
}
interface HistoryState {
  loaded: boolean;
  loading: boolean;
  more: boolean;
}
export interface AppState {
  ready: boolean;
  ws: "connecting" | "open" | "closed";
  authRequired: boolean;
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
  muted: Record<string, true>;
  keepUnread: Record<string, true>;
  toasts: Toast[];
  sidebarOpen: boolean;
  prefs: Prefs;
  focusRequest: ActiveBuffer | null;
  channelList: { networkId: string; status: "loading" | "done"; channels: ChannelListItem[] } | null;
}

export const bufKey = (networkId: string, target: string) => `${networkId}\n${target.toLowerCase()}`;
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
  authRequired: false,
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
  muted: load<Record<string, true>>(MUTED_KEY, {}),
  keepUnread: load<Record<string, true>>(KEEP_UNREAD_KEY, {}),
  toasts: [],
  sidebarOpen: false,
  prefs: load<Prefs>(PREFS_KEY, { monospace: false, showEvents: true, hideAnnounces: false, userListOpen: true, networkSort: "alpha", networkOrder: [] }),
  focusRequest: null,
  channelList: null,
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
export function setPrefs(p: Partial<Prefs>) {
  setState((s) => {
    const prefs = { ...s.prefs, ...p };
    save(PREFS_KEY, prefs);
    return { prefs };
  });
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
  setState((s) => {
    const hidden = { ...s.hidden };
    delete hidden[key];
    save(HIDDEN_KEY, hidden);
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
  if (shouldMark) markRead(networkId, target);
}
export function closeQuery(networkId: string, target: string) {
  setState((s) => {
    const hidden = { ...s.hidden, [bufKey(networkId, target)]: true as const };
    save(HIDDEN_KEY, hidden);
    const a = s.active;
    const was = a && a.networkId === networkId && a.target.toLowerCase() === target.toLowerCase();
    return { hidden, active: was ? { networkId, target: STATUS } : a };
  });
}
export function toggleMute(networkId: string, target: string) {
  const key = bufKey(networkId, target);
  setState((s) => {
    const muted = { ...s.muted };
    if (muted[key]) delete muted[key];
    else muted[key] = true;
    save(MUTED_KEY, muted);
    return { muted };
  });
  markRead(networkId, target);
}
export function toggleKeepUnread(networkId: string, target: string) {
  const key = bufKey(networkId, target);
  setState((s) => {
    const keepUnread = { ...s.keepUnread };
    if (keepUnread[key]) delete keepUnread[key];
    else keepUnread[key] = true;
    save(KEEP_UNREAD_KEY, keepUnread);
    return { keepUnread };
  });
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
export function handleEvent(ev: ServerEvent) {
  switch (ev.type) {
    case "init_state": {
      applyState(ev.data);
      break;
    }
    case "network_state":
      setState((s) => ({ netStates: { ...s.netStates, [ev.data.networkId]: ev.data } }));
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
        let buf = rawBuf;
        if (isVisibleActive && (rawBuf.unread > 0 || rawBuf.mentions > 0)) {
          buf = { ...rawBuf, unread: 0, announceUnread: 0, mentions: 0 };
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
        }
        return patch;
      });
      break;
    }
    case "cleared": {
      const key = bufKey(ev.data.networkId, ev.data.target);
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
      setState({ channelList: ev.data });
      break;
    case "error":
      toast("error", ev.data);
      break;
  }
}

function applyState(d: State) {
  setState((s) => {
    const netStates: Record<string, NetworkState> = {};
    for (const n of d.states) netStates[n.networkId] = n;
    let active = s.active;
    if (active && !d.networks.some((n) => n.id === active!.networkId)) active = null;
    if (!active && d.networks.length) active = { networkId: d.networks[0].id, target: STATUS };
    return {
      ready: true,
      networks: d.networks,
      nickServModal: s.nickServModal && netStates[s.nickServModal.networkId] ? s.nickServModal : null,
      nickServPrompt: s.nickServPrompt && netStates[s.nickServPrompt.networkId] ? s.nickServPrompt : null,
      netStates,
      alerts: d.alerts,
      transfers: d.transfers,
      offers: d.offers,
      settings: d.settings,
      active,
      // re-sync history on (re)connect so nothing is missed while offline
      history: initialised ? Object.fromEntries(Object.entries(s.history).map(([k, h]) => [k, { ...h, loaded: false }])) : s.history,
    };
  });
  initialised = true;
}

// ---------------------------------------------------------------- history
export async function loadHistory(networkId: string, target: string, older = false) {
  const key = bufKey(networkId, target);
  const h = state.history[key];
  if (h?.loading || (!older && h?.loaded)) return;
  setState((s) => ({ history: { ...s.history, [key]: { loaded: h?.loaded ?? false, more: h?.more ?? true, loading: true } } }));
  const existing = state.messages[key] || [];
  const before = older && existing.length ? existing[0].id : undefined;
  const limit = 100;
  try {
    const rows = await api.messages(networkId, target, before, limit);
    setState((s) => ({
      messages: { ...s.messages, [key]: mergeMessages(s.messages[key] || [], rows) },
      history: {
        ...s.history,
        [key]: { loaded: true, loading: false, more: older || !s.history[key]?.loaded ? rows.length >= limit : (s.history[key]?.more ?? false) },
      },
    }));
  } catch (e) {
    setState((s) => ({ history: { ...s.history, [key]: { loaded: !!h?.loaded, more: h?.more ?? true, loading: false } } }));
    if (!(e instanceof ApiError && e.status === 401)) toast("error", errText(e));
  }
}

// ---------------------------------------------------------------- websocket
let socket: WebSocket | null = null;
let retry = 0;
let retryTimer: ReturnType<typeof setTimeout> | undefined;
let stopped = false;

export function startConnection() {
  stopped = false;
  clearTimeout(retryTimer);
  if (socket && socket.readyState <= 1) return;
  setState({ ws: "connecting" });
  let ws: WebSocket;
  try {
    ws = new WebSocket(wsUrl());
  } catch {
    scheduleRetry();
    return;
  }
  socket = ws;
  ws.onopen = () => {
    retry = 0;
    setState({ ws: "open", authRequired: false });
  };
  ws.onmessage = (e) => {
    try {
      handleEvent(JSON.parse(e.data as string) as ServerEvent);
    } catch {
      /* ignore malformed frame */
    }
  };
  ws.onclose = () => {
    if (socket === ws) socket = null;
    setState({ ws: "closed" });
    if (stopped) return;
    // A rejected upgrade gives no status code — probe REST to detect a 401.
    api.state().then(
      () => scheduleRetry(),
      (e) => {
        if (e instanceof ApiError && e.status === 401) return; // handler shows login
        scheduleRetry();
      },
    );
  };
  ws.onerror = () => ws.close();
}
function scheduleRetry() {
  clearTimeout(retryTimer);
  const delay = Math.min(15000, 1000 * 2 ** Math.min(retry++, 4));
  retryTimer = setTimeout(startConnection, delay);
}
export function stopConnection() {
  stopped = true;
  clearTimeout(retryTimer);
  for (const item of pendingMarkReads.values()) clearTimeout(item.timer);
  pendingMarkReads.clear();
  socket?.close();
  socket = null;
}

setUnauthorizedHandler(() => {
  if (!state.authRequired) {
    stopConnection();
    setState({ authRequired: true, ws: "closed" });
  }
});

/** Called by the login modal. Resolves true when the token was accepted. */
export async function login(password: string): Promise<boolean> {
  setToken(password);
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
  setState({ authRequired: true, ready: false });
}
export const hasToken = () => !!getToken();

export async function bootstrap() {
  try {
    applyState(await api.state());
    startConnection();
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) return; // login modal
    toast("error", "Cannot reach server: " + errText(e));
    scheduleRetryBootstrap();
  }
}
function scheduleRetryBootstrap() {
  setTimeout(() => {
    if (!state.ready && !state.authRequired) void bootstrap();
  }, 3000);
}

// ---------------------------------------------------------------- actions
export function markRead(networkId: string, target: string) {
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

export function openNickServ(networkId: string) {
  const prompt = state.nickServPrompt;
  setState({
    nickServModal: prompt?.networkId === networkId ? prompt : { networkId },
    sidebarOpen: false,
  });
}

export function closeChannelList() {
  setState({ channelList: null });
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
