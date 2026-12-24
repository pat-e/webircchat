import { useMemo, useState } from "react";
import {
  ArrowDown,
  ArrowDownAZ,
  ArrowUp,
  ArrowUpDown,
  Bell,
  Bot,
  CheckCheck,
  ChevronDown,
  ChevronRight,
  Download,
  Hash,
  KeyRound,
  List,
  LogOut,
  MessageSquare,
  MoreHorizontal,
  Pencil,
  Pin,
  Plug,
  PlugZap,
  Plus,
  Search,
  Settings as SettingsIcon,
  Shield,
  Terminal,
  Trash2,
  User as UserIcon,
  Volume2,
  VolumeX,
  X,
} from "lucide-react";
import type { BufferState, MuteEntry, NetworkState, PublicNetwork } from "@webircchat/shared";
import { api } from "../lib/api";
import { isChannel } from "../lib/format";
import {
  bufKey,
  formatMuteRemaining,
  guard,
  hasToken,
  isMutedEntry,
  logout,
  markAllRead,
  openBuffer,
  openChannelList,
  openNickServ,
  requestFocus,
  sendText,
  setPrefs,
  setSidebarOpen,
  setView,
  STATUS,
  toast,
  unmuteBuffer,
  useStore,
  visibleUnread,
  type View,
} from "../lib/store";
import { Badge, Btn, cx, Modal } from "./ui";
import { BufferContextMenu, type BufferMenuState } from "./BufferContextMenu";
import { NetworkModal } from "./NetworkModal";

const dot: Record<NetworkState["status"], string> = {
  connected: "bg-emerald-400",
  connecting: "bg-amber-400 animate-pulse",
  reconnecting: "bg-amber-400 animate-pulse",
  disconnected: "bg-red-500",
};

export const ACTIVE_STATUSES = ["queued", "paused", "requesting", "waiting_bot", "downloading", "extracting"] as const;

export function Sidebar() {
  const view = useStore((s) => s.view);
  const ws = useStore((s) => s.ws);
  const transfers = useStore((s) => s.transfers);
  const networks = useStore((s) => s.networks);
  const netStates = useStore((s) => s.netStates);
  const muted = useStore((s) => s.muted);
  const keepUnread = useStore((s) => s.keepUnread);
  const prefs = useStore((s) => s.prefs);
  const open = useStore((s) => s.sidebarOpen);
  const activeAlerts = useStore((s) => s.alerts.filter((a) => a.status === "active").length);
  const busy = useMemo(() => transfers.filter((t) => (ACTIVE_STATUSES as readonly string[]).includes(t.status)).length, [transfers]);
  const [editing, setEditing] = useState<PublicNetwork | "new" | null>(null);
  const [confirmReadAll, setConfirmReadAll] = useState(false);
  const [menu, setMenu] = useState<BufferMenuState | null>(null);

  const readAllStats = useMemo(() => {
    const netNames = new Map(networks.map((n) => [n.id, n.name]));
    let clearableVisible = 0;
    let clearableTotal = 0;
    const protectedUnread: { networkName: string; target: string }[] = [];
    for (const [networkId, ns] of Object.entries(netStates)) {
      for (const b of ns.buffers) {
        const key = bufKey(networkId, b.target);
        const hasVisible = !isMutedEntry(muted[key]) && (visibleUnread(prefs.hideAnnounces, b) > 0 || b.mentions > 0);
        if (keepUnread[key]) {
          if (hasVisible) protectedUnread.push({ networkName: netNames.get(networkId) ?? networkId, target: b.target });
          continue;
        }
        if (b.unread > 0 || b.mentions > 0) clearableTotal++;
        if (hasVisible) clearableVisible++;
      }
    }
    return { clearableVisible, clearableTotal, protectedUnread };
  }, [networks, netStates, muted, keepUnread, prefs.hideAnnounces]);

  const orderedNetworks = useMemo(() => {
    const list = networks.slice();
    if (prefs.networkSort !== "manual") {
      return list.sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: "base" }));
    }
    const rank = new Map(prefs.networkOrder.map((id, idx) => [id, idx]));
    return list.sort((a, b) => {
      const ra = rank.get(a.id) ?? Number.MAX_SAFE_INTEGER;
      const rb = rank.get(b.id) ?? Number.MAX_SAFE_INTEGER;
      return ra !== rb ? ra - rb : a.name.localeCompare(b.name, undefined, { sensitivity: "base" });
    });
  }, [networks, prefs.networkSort, prefs.networkOrder]);

  const toggleNetworkSort = () => {
    if (prefs.networkSort === "manual") {
      setPrefs({ networkSort: "alpha" });
    } else {
      setPrefs({ networkSort: "manual", networkOrder: orderedNetworks.map((n) => n.id) });
    }
  };

  const moveNetwork = (id: string, delta: -1 | 1) => {
    const ids = orderedNetworks.map((n) => n.id);
    const idx = ids.indexOf(id);
    const nextIdx = idx + delta;
    if (idx < 0 || nextIdx < 0 || nextIdx >= ids.length) return;
    [ids[idx], ids[nextIdx]] = [ids[nextIdx], ids[idx]];
    setPrefs({ networkSort: "manual", networkOrder: ids });
  };

  const tabs: { id: View; label: string; icon: JSX.Element; badge?: number }[] = [
    { id: "chat", label: "Chat", icon: <MessageSquare size={16} /> },
    { id: "downloads", label: "Downloads", icon: <Download size={16} />, badge: busy },
    { id: "search", label: "Search", icon: <Search size={16} /> },
    { id: "settings", label: "Settings", icon: <SettingsIcon size={16} /> },
    { id: "alerts", label: "Alerts", icon: <Bell size={16} />, badge: activeAlerts },
  ];

  return (
    <>
      {open && <div className="fixed inset-0 z-30 bg-black/60 lg:hidden" onClick={() => setSidebarOpen(false)} />}
      <aside
        className={cx(
          "fixed inset-y-0 left-0 z-40 flex w-72 max-w-[85vw] flex-col border-r border-zinc-800 bg-zinc-950 transition-transform lg:static lg:z-auto lg:w-64 lg:max-w-none lg:translate-x-0 lg:shrink-0 xl:w-72",
          open ? "translate-x-0" : "-translate-x-full",
        )}
      >
        <div className="flex items-center gap-2 px-3 py-3">
          <span className="grid h-7 w-7 place-items-center rounded-lg bg-emerald-500 text-emerald-950">
            <MessageSquare size={16} strokeWidth={2.5} />
          </span>
          <span className="text-base font-semibold tracking-tight text-white">webircchat</span>
          {hasToken() && (
            <button
              type="button"
              onClick={logout}
              className="ml-auto rounded p-1 text-zinc-500 transition-colors hover:bg-zinc-800 hover:text-zinc-200"
              title="Sign out"
              aria-label="Sign out"
            >
              <LogOut size={14} />
            </button>
          )}
          <button
            type="button"
            onClick={() => setPrefs({ streamerMode: !prefs.streamerMode })}
            className={cx(
              "rounded p-1 transition-colors",
              !hasToken() && "ml-auto",
              prefs.streamerMode
                ? "bg-purple-500/20 text-purple-300 ring-1 ring-purple-500/40 hover:bg-purple-500/30"
                : "text-zinc-500 hover:bg-zinc-800 hover:text-zinc-200",
            )}
            title={
              prefs.streamerMode
                ? "Streamer Mode ON — IPs, hostnames & emails are hidden (click to turn off)"
                : "Enable Streamer Mode — hides IPs, hostnames & emails"
            }
            aria-label={prefs.streamerMode ? "Disable Streamer Mode" : "Enable Streamer Mode"}
            aria-pressed={prefs.streamerMode}
          >
            <Shield size={14} />
          </button>
          <span
            className="flex items-center gap-1.5 text-xs text-zinc-500"
            title={ws === "open" ? "Live connection to the server" : ws === "connecting" ? "Connecting to the server…" : "Disconnected — retrying"}
          >
            <span className={cx("h-2 w-2 rounded-full", ws === "open" ? "bg-emerald-400" : ws === "connecting" ? "bg-amber-400 animate-pulse" : "bg-red-500")} />
            {ws === "open" ? "live" : ws === "connecting" ? "connecting" : "offline"}
          </span>
          <button className="rounded p-1 text-zinc-400 hover:bg-zinc-800 lg:hidden" onClick={() => setSidebarOpen(false)} aria-label="Close menu">
            <X size={18} />
          </button>
        </div>

        <nav className="grid grid-cols-[auto_1fr] gap-1 px-2 pb-2">
          {tabs.map((t) => (
            <button
              key={t.id}
              onClick={() => setView(t.id)}
              className={cx(
                "flex items-center gap-1.5 rounded-md px-2 py-1.5 text-sm transition-colors",
                t.id === "alerts" && "col-span-2",
                view === t.id ? "bg-indigo-600/20 text-indigo-200 ring-1 ring-indigo-500/40" : "text-zinc-400 hover:bg-zinc-900 hover:text-zinc-100",
              )}
            >
              {t.icon}
              <span className="truncate">{t.label}</span>
              {!!t.badge && <span className={cx("ml-auto rounded-full px-1.5 text-[11px] font-semibold leading-4",
                t.id === "alerts" ? "bg-red-500/20 text-red-300" : "bg-emerald-500 text-emerald-950")}>{t.badge}</span>}
            </button>
          ))}
        </nav>

        <div className="flex items-center justify-between border-t border-zinc-800 px-3 pb-1 pt-2 text-[11px] font-semibold uppercase tracking-wider text-zinc-500">
          Networks
          <div className="flex items-center gap-1">
            {networks.length > 0 && (
              <button
                onClick={() => setConfirmReadAll(true)}
                disabled={readAllStats.clearableTotal === 0}
                className={cx(
                  "rounded p-0.5 hover:bg-zinc-800 hover:text-white disabled:pointer-events-none disabled:opacity-35",
                  readAllStats.clearableVisible > 0 && "text-amber-300 hover:text-amber-200",
                )}
                title={
                  readAllStats.clearableVisible > 0
                    ? `Mark all read (${readAllStats.clearableVisible} with unread)`
                    : "Mark all read"
                }
                aria-label="Mark all read"
              >
                <CheckCheck size={14} />
              </button>
            )}
            {networks.length > 1 && (
              <button
                onClick={toggleNetworkSort}
                className={cx("rounded p-0.5 hover:bg-zinc-800 hover:text-white", prefs.networkSort === "manual" && "text-indigo-300")}
                title={prefs.networkSort === "manual" ? "Manual sort active — click for A–Z alphabetical" : "Sorted A–Z — click for manual sorting"}
                aria-label="Toggle network sort order"
              >
                {prefs.networkSort === "manual" ? <ArrowUpDown size={13} /> : <ArrowDownAZ size={13} />}
              </button>
            )}
            <button onClick={() => setEditing("new")} className="rounded p-0.5 hover:bg-zinc-800 hover:text-white" title="Add network" aria-label="Add network">
              <Plus size={14} />
            </button>
          </div>
        </div>

        <div className="min-h-0 flex-1 overflow-y-auto px-1.5 pb-2">
          {orderedNetworks.length === 0 && <p className="px-2 py-4 text-sm text-zinc-500">No networks yet. Add one to start chatting.</p>}
          {orderedNetworks.map((n, idx) => (
            <NetworkTree
              key={n.id}
              network={n}
              onEdit={() => setEditing(n)}
              onOpenMenu={setMenu}
              canMoveUp={prefs.networkSort === "manual" && idx > 0}
              canMoveDown={prefs.networkSort === "manual" && idx < orderedNetworks.length - 1}
              onMoveUp={() => moveNetwork(n.id, -1)}
              onMoveDown={() => moveNetwork(n.id, 1)}
            />
          ))}
        </div>

        <div className="flex items-center gap-2 border-t border-zinc-800 p-2">
          <Btn kind="outline" className="flex-1" onClick={() => setEditing("new")}>
            <Plus size={14} /> Add Network
          </Btn>
        </div>
      </aside>
      {editing && <NetworkModal network={editing === "new" ? undefined : editing} onClose={() => setEditing(null)} />}
      {menu && <BufferContextMenu menu={menu} onClose={() => setMenu(null)} />}
      {confirmReadAll && (
        <Modal
          title="Mark all as read?"
          onClose={() => setConfirmReadAll(false)}
          footer={
            <>
              <Btn kind="outline" autoFocus onClick={() => setConfirmReadAll(false)}>
                Cancel
              </Btn>
              <Btn
                kind="danger"
                onClick={() => {
                  const count = markAllRead();
                  setConfirmReadAll(false);
                  if (count > 0) toast("success", `Marked ${count} ${count === 1 ? "buffer" : "buffers"} as read`);
                }}
              >
                Mark all read
              </Btn>
            </>
          }
        >
          <p className="text-sm text-zinc-300">
            Clear unread badges on{" "}
            <strong>
              {readAllStats.clearableVisible || readAllStats.clearableTotal}{" "}
              {(readAllStats.clearableVisible || readAllStats.clearableTotal) === 1 ? "channel or chat" : "channels & chats"}
            </strong>{" "}
            across your networks?
          </p>
          {readAllStats.protectedUnread.length > 0 ? (
            <div className="mt-3 rounded-lg border border-sky-500/30 bg-sky-500/10 px-3 py-2 text-xs text-sky-200">
              <div className="font-medium">Protected — will stay unread ({readAllStats.protectedUnread.length}):</div>
              <div className="mt-1 flex flex-wrap gap-1.5">
                {readAllStats.protectedUnread.map((p) => (
                  <Badge key={`${p.networkName}:${p.target}`} tone="sky">
                    {p.target} ({p.networkName})
                  </Badge>
                ))}
              </div>
            </div>
          ) : (
            <p className="mt-2 text-xs text-zinc-500">
              Tip: Right-click any channel, bot, or direct message to protect it from Mark all read.
            </p>
          )}
        </Modal>
      )}
    </>
  );
}

function BufferRow({
  networkId,
  b,
  unread,
  active,
  dim,
  isBot,
  muteEntry,
  keepUnread,
  onOpenMenu,
}: {
  networkId: string;
  b: BufferState;
  unread: number;
  active: boolean;
  dim?: boolean;
  isBot?: boolean;
  muteEntry?: MuteEntry;
  keepUnread?: boolean;
  onOpenMenu: (m: BufferMenuState) => void;
}) {
  const isStatus = b.target === STATUS;
  const muted = isMutedEntry(muteEntry);
  const remaining = formatMuteRemaining(muteEntry);
  const label = isStatus ? "*status" : isChannel(b.target) ? b.target.replace(/^#/, "") : b.target;
  const icon = isStatus ? <Terminal size={14} /> : isChannel(b.target) ? <Hash size={14} /> : isBot ? <Bot size={14} className={muted ? "text-zinc-500" : "text-emerald-400"} /> : <UserIcon size={14} />;

  const openMenuAt = (x: number, y: number) => {
    const selectedText = typeof window !== "undefined" ? window.getSelection()?.toString().trim() ?? "" : "";
    onOpenMenu({
      networkId,
      target: b.target,
      joined: b.joined,
      hasUnread: unread > 0 || b.mentions > 0,
      muteEntry,
      keepUnread: !!keepUnread,
      selectedText,
      x,
      y,
    });
  };

  return (
    <div
      className={cx(
        "group flex cursor-pointer items-center gap-1.5 rounded-md py-1 pl-6 pr-1.5 text-sm",
        active ? "bg-zinc-800 text-white" : "hover:bg-zinc-900",
        !active &&
          (muted
            ? "text-zinc-500"
            : b.mentions
              ? "font-semibold text-red-300"
              : unread
                ? "font-medium text-amber-200"
                : dim
                  ? "text-zinc-600"
                  : "text-zinc-400"),
      )}
      onClick={() => openBuffer(networkId, b.target)}
      onContextMenu={(e) => {
        if (e.shiftKey) return;
        e.preventDefault();
        openMenuAt(e.clientX, e.clientY);
      }}
      role="button"
    >
      <span className="shrink-0 opacity-70">{icon}</span>
      <span className="flex min-w-0 flex-1 items-baseline gap-1">
        <span className="truncate">{label}</span>
        {isChannel(b.target) && b.joined && b.users.length > 0 && (
          <span className="shrink-0 text-xs font-normal tabular-nums text-zinc-500" title={`${b.users.length} users in ${b.target}`}>
            ({b.users.length})
          </span>
        )}
      </span>
      {keepUnread && (
        <span className="shrink-0 text-sky-400/90" title="Protected from Mark all read">
          <Pin size={11} />
        </span>
      )}
      {muted && remaining && (
        <span className="shrink-0 text-[10px] tabular-nums text-zinc-600" title={`Muted (${remaining} remaining)`}>
          {remaining}
        </span>
      )}
      {muted && !active && unread > 0 && (
        <span className="shrink-0 rounded-full border border-zinc-700 px-1.5 text-[10px] leading-4 tabular-nums text-zinc-400" title={`${unread} unread`}>
          {unread}
        </span>
      )}
      {!muted &&
        !active &&
        (b.mentions > 0 ? (
          <span className="shrink-0 rounded-full bg-red-500 px-1.5 text-[11px] font-bold leading-4 text-white" title={`${b.mentions} mention(s)`}>
            {b.mentions}
          </span>
        ) : unread > 0 ? (
          <span className="shrink-0 rounded-full bg-amber-500/80 px-1.5 text-[11px] font-bold leading-4 text-amber-950">{unread}</span>
        ) : null)}
      {muted && (
        <button
          className="shrink-0 rounded p-0.5 text-zinc-500 opacity-70 hover:bg-zinc-700 hover:text-white group-hover:opacity-100 focus:opacity-100"
          onClick={(e) => {
            e.stopPropagation();
            unmuteBuffer(networkId, b.target);
          }}
          title={`Unmute ${label}`}
          aria-label={`Unmute ${label}`}
        >
          <Volume2 size={12} />
        </button>
      )}
      <button
        className="shrink-0 rounded p-0.5 text-zinc-500 opacity-0 hover:bg-zinc-700 hover:text-white group-hover:opacity-100 focus:opacity-100 max-lg:opacity-60"
        onClick={(e) => {
          e.stopPropagation();
          const rect = e.currentTarget.getBoundingClientRect();
          openMenuAt(rect.right, rect.bottom + 4);
        }}
        title={`Options for ${label} (or right-click)`}
        aria-label={`Options for ${label}`}
      >
        <MoreHorizontal size={13} />
      </button>
    </div>
  );
}

function NetworkTree({
  network: n,
  onEdit,
  onOpenMenu,
  canMoveUp,
  canMoveDown,
  onMoveUp,
  onMoveDown,
}: {
  network: PublicNetwork;
  onEdit: () => void;
  onOpenMenu: (m: BufferMenuState) => void;
  canMoveUp?: boolean;
  canMoveDown?: boolean;
  onMoveUp?: () => void;
  onMoveDown?: () => void;
}) {
  const ns = useStore((s) => s.netStates[n.id]);
  const active = useStore((s) => s.active);
  const view = useStore((s) => s.view);
  const hidden = useStore((s) => s.hidden);
  const muted = useStore((s) => s.muted);
  const keepUnread = useStore((s) => s.keepUnread);
  const hideAnnounces = useStore((s) => s.prefs.hideAnnounces);
  const transfers = useStore((s) => s.transfers);
  const offers = useStore((s) => s.offers);
  const [collapsed, setCollapsed] = useState(false);
  const [botsCollapsed, setBotsCollapsed] = useState(false);
  const [mutedCollapsed, setMutedCollapsed] = useState(true);
  const [joining, setJoining] = useState(false);
  const [chan, setChan] = useState("");
  const [confirmDel, setConfirmDel] = useState(false);
  const status = ns?.status ?? "disconnected";
  const connected = status === "connected";
  const isActive = (t: string) => view === "chat" && active?.networkId === n.id && active.target.toLowerCase() === t.toLowerCase();

  const botNicks = useMemo(() => {
    const s = new Set<string>();
    for (const t of transfers) if (t.networkId === n.id && t.bot) s.add(t.bot.toLowerCase());
    for (const o of offers) if (o.networkId === n.id && o.bot) s.add(o.bot.toLowerCase());
    return s;
  }, [transfers, offers, n.id]);

  const { statusBuf, statusMuted, channels, queries, botQueries, mutedBuffers } = useMemo(() => {
    const bufs = ns?.buffers ?? [];
    const sorted = bufs.slice().sort((a, b) => a.target.localeCompare(b.target, undefined, { sensitivity: "base" }));
    const isMuted = (target: string) => isMutedEntry(muted[bufKey(n.id, target)]);
    const sBuf = bufs.find((b) => b.target === STATUS) ?? { target: STATUS, topic: "", users: [], unread: 0, mentions: 0, joined: false };
    const sMuted = isMuted(STATUS);
    const allChannels = sorted.filter((b) => isChannel(b.target) && (b.joined || !connected));
    const visibleQueries = sorted.filter((b) => b.target !== STATUS && !isChannel(b.target) && !hidden[bufKey(n.id, b.target)]);
    const normalQueries = visibleQueries.filter((b) => !botNicks.has(b.target.toLowerCase()));
    const bots = visibleQueries.filter((b) => botNicks.has(b.target.toLowerCase()));
    return {
      statusBuf: sBuf,
      statusMuted: sMuted,
      channels: allChannels.filter((b) => !isMuted(b.target)),
      queries: normalQueries.filter((b) => !isMuted(b.target)),
      botQueries: bots.filter((b) => !isMuted(b.target)),
      mutedBuffers: [
        ...(sMuted ? [sBuf] : []),
        ...allChannels.filter((b) => isMuted(b.target)),
        ...normalQueries.filter((b) => isMuted(b.target)),
        ...bots.filter((b) => isMuted(b.target)),
      ],
    };
  }, [ns, connected, hidden, muted, n.id, botNicks]);

  const unreadOf = (b: BufferState) => visibleUnread(hideAnnounces, b);

  const totals = useMemo(
    () =>
      (ns?.buffers ?? []).reduce(
        (a, b) => (isMutedEntry(muted[bufKey(n.id, b.target)]) ? a : { u: a.u + visibleUnread(hideAnnounces, b), m: a.m + b.mentions }),
        { u: 0, m: 0 },
      ),
    [ns, muted, hideAnnounces, n.id],
  );

  const join = async () => {
    const raw = chan.trim().replace(/\s+/g, "");
    if (!raw) return;
    const name = /^[#&+!]/.test(raw) ? raw : "#" + raw;
    setChan("");
    setJoining(false);
    requestFocus(n.id, name);
    if (!(await sendText(n.id, STATUS, `/join ${name}`))) return;
  };

  return (
    <div className="mb-1">
      <div className="group flex items-center gap-1 rounded-md px-1 py-1 text-sm hover:bg-zinc-900">
        <button onClick={() => setCollapsed((c) => !c)} className="rounded p-0.5 text-zinc-500 hover:text-white" aria-label={collapsed ? "Expand" : "Collapse"}>
          {collapsed ? <ChevronRight size={14} /> : <ChevronDown size={14} />}
        </button>
        <span className={cx("h-2.5 w-2.5 shrink-0 rounded-full", dot[status])} title={status} />
        <span className="min-w-0 flex-1 truncate font-medium text-zinc-200" title={`${n.host}:${n.port}${ns?.nick ? ` as ${ns.nick}` : ""}`}>
          {n.name}
        </span>
        {collapsed && (totals.m > 0 || totals.u > 0) && (
          <span className={cx("rounded-full px-1.5 text-[11px] font-bold leading-4", totals.m ? "bg-red-500 text-white" : "bg-amber-500/80 text-amber-950")}>{totals.m || totals.u}</span>
        )}
        <div className="flex items-center opacity-60 transition-opacity group-hover:opacity-100 max-lg:opacity-100">
          {canMoveUp && (
            <button className="rounded p-0.5 text-zinc-400 hover:bg-zinc-800 hover:text-white" title="Move up" aria-label={`Move ${n.name} up`} onClick={onMoveUp}>
              <ArrowUp size={12} />
            </button>
          )}
          {canMoveDown && (
            <button className="rounded p-0.5 text-zinc-400 hover:bg-zinc-800 hover:text-white" title="Move down" aria-label={`Move ${n.name} down`} onClick={onMoveDown}>
              <ArrowDown size={12} />
            </button>
          )}
          {connected && (
            <>
              <button
                className={cx("rounded p-1 hover:bg-zinc-800", ns?.identified ? "text-emerald-400 hover:text-emerald-300" : "text-zinc-400 hover:text-white")}
                title={ns?.identified ? "NickServ Helper (identified)" : "NickServ Helper"}
                aria-label={`NickServ Helper — ${n.name}`}
                onClick={() => openNickServ(n.id)}
              >
                <KeyRound size={13} />
              </button>
              <button className="rounded p-1 text-zinc-400 hover:bg-zinc-800 hover:text-white" title="Browse channel list (/list)" aria-label="Browse channel list" onClick={() => openChannelList(n.id)}>
                <List size={13} />
              </button>
              <button className="rounded p-1 text-zinc-400 hover:bg-zinc-800 hover:text-white" title="Join channel" aria-label="Join channel" onClick={() => setJoining((j) => !j)}>
                <Plus size={13} />
              </button>
            </>
          )}
          <button
            className="rounded p-1 text-zinc-400 hover:bg-zinc-800 hover:text-white"
            title={status === "disconnected" ? "Connect" : "Disconnect"}
            aria-label={status === "disconnected" ? "Connect" : "Disconnect"}
            onClick={() => void guard(status === "disconnected" ? api.connect(n.id) : api.disconnect(n.id))}
          >
            {status === "disconnected" ? <Plug size={13} /> : <PlugZap size={13} />}
          </button>
          <button className="rounded p-1 text-zinc-400 hover:bg-zinc-800 hover:text-white" title="Edit network" aria-label="Edit network" onClick={onEdit}>
            <Pencil size={13} />
          </button>
          <button className="rounded p-1 text-zinc-400 hover:bg-zinc-800 hover:text-red-400" title="Delete network" aria-label="Delete network" onClick={() => setConfirmDel(true)}>
            <Trash2 size={13} />
          </button>
        </div>
      </div>

      {!collapsed && (
        <div>
          {mutedBuffers.length > 0 && (
            <div className="mb-0.5">
              <button
                type="button"
                onClick={() => setMutedCollapsed((c) => !c)}
                className="flex w-full items-center gap-1.5 rounded-md py-1 pl-5 pr-2 text-[11px] font-semibold uppercase tracking-wider text-zinc-500 hover:bg-zinc-900 hover:text-zinc-300"
                aria-expanded={!mutedCollapsed}
              >
                {mutedCollapsed ? <ChevronRight size={12} /> : <ChevronDown size={12} />}
                <VolumeX size={12} className="text-zinc-500" />
                <span>Muted</span>
                <span className="ml-auto text-[10px] font-normal text-zinc-600">{mutedBuffers.length}</span>
              </button>
              {!mutedCollapsed &&
                mutedBuffers.map((b) => (
                  <BufferRow
                    key={b.target}
                    networkId={n.id}
                    b={b}
                    unread={unreadOf(b)}
                    active={isActive(b.target)}
                    dim={isChannel(b.target) ? !b.joined : true}
                    isBot={botNicks.has(b.target.toLowerCase())}
                    muteEntry={muted[bufKey(n.id, b.target)]}
                    keepUnread={!!keepUnread[bufKey(n.id, b.target)]}
                    onOpenMenu={onOpenMenu}
                  />
                ))}
            </div>
          )}
          {!statusMuted && (
            <BufferRow
              networkId={n.id}
              b={statusBuf}
              unread={unreadOf(statusBuf)}
              active={isActive(STATUS)}
              keepUnread={!!keepUnread[bufKey(n.id, STATUS)]}
              onOpenMenu={onOpenMenu}
            />
          )}
          {channels.map((b) => (
            <BufferRow
              key={b.target}
              networkId={n.id}
              b={b}
              unread={unreadOf(b)}
              active={isActive(b.target)}
              dim={!b.joined}
              keepUnread={!!keepUnread[bufKey(n.id, b.target)]}
              onOpenMenu={onOpenMenu}
            />
          ))}
          {queries.map((b) => (
            <BufferRow
              key={b.target}
              networkId={n.id}
              b={b}
              unread={unreadOf(b)}
              active={isActive(b.target)}
              keepUnread={!!keepUnread[bufKey(n.id, b.target)]}
              onOpenMenu={onOpenMenu}
            />
          ))}
          {botQueries.length > 0 && (
            <div className="mt-1">
              <button
                type="button"
                onClick={() => setBotsCollapsed((c) => !c)}
                className="flex w-full items-center gap-1.5 rounded-md py-1 pl-5 pr-2 text-[11px] font-semibold uppercase tracking-wider text-zinc-500 hover:bg-zinc-900 hover:text-zinc-300"
              >
                {botsCollapsed ? <ChevronRight size={12} /> : <ChevronDown size={12} />}
                <Bot size={12} className="text-emerald-400/80" />
                <span>XDCC Bots</span>
                <span className="ml-auto text-[10px] font-normal text-zinc-600">{botQueries.length}</span>
              </button>
              {!botsCollapsed &&
                botQueries.map((b) => (
                  <BufferRow
                    key={b.target}
                    networkId={n.id}
                    b={b}
                    unread={unreadOf(b)}
                    active={isActive(b.target)}
                    isBot
                    keepUnread={!!keepUnread[bufKey(n.id, b.target)]}
                    onOpenMenu={onOpenMenu}
                  />
                ))}
            </div>
          )}
          {joining && connected && (
            <form
              className="py-1 pl-6 pr-1.5"
              onSubmit={(e) => {
                e.preventDefault();
                void join();
              }}
            >
              <input
                autoFocus
                value={chan}
                onChange={(e) => setChan(e.target.value)}
                onBlur={() => !chan && setJoining(false)}
                onKeyDown={(e) => e.key === "Escape" && setJoining(false)}
                placeholder="#channel — Enter to join"
                className="w-full rounded border border-zinc-700 bg-zinc-900 px-2 py-1 text-sm text-zinc-100 placeholder:text-zinc-600 focus:border-indigo-500 focus:outline-none"
              />
            </form>
          )}
        </div>
      )}

      {confirmDel && (
        <Modal
          title="Delete network"
          onClose={() => setConfirmDel(false)}
          footer={
            <>
              <Btn kind="ghost" onClick={() => setConfirmDel(false)}>
                Cancel
              </Btn>
              <Btn
                kind="danger"
                onClick={async () => {
                  setConfirmDel(false);
                  await guard(api.deleteNetwork(n.id), `Deleted ${n.name}`);
                }}
              >
                Delete
              </Btn>
            </>
          }
        >
          <p className="text-sm text-zinc-300">
            Delete <strong>{n.name}</strong> and its saved settings? Queued transfers for this network are removed too. Downloaded files stay on disk.
          </p>
          <div className="mt-2">
            <Badge tone="amber">{n.host}</Badge>
          </div>
        </Modal>
      )}
    </div>
  );
}
