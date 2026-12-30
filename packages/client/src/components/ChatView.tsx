import { useEffect, useRef, useState } from "react";
import { ArrowDownToLine, ArrowUpToLine, Bookmark, Check, ChevronDown, ChevronUp, Filter, Hash, Link2, LogOut, Menu, MessageSquare, Pin, Plus, Terminal, User as UserIcon, Users, Volume2, VolumeX, X } from "lucide-react";
import { parseSmartPaste } from "@webircchat/shared";
import { api } from "../lib/api";
import { isChannel } from "../lib/format";
import { bufKey, clearArchiveBookmark, closeQuery, errText, formatMuteRemaining, isMutedEntry, markRead, openNickServ, sendText, setState, setSidebarOpen, setPrefs, STATUS, toast, toggleKeepUnread, toggleMute, useStore } from "../lib/store";
import { Composer } from "./Composer";
import { Formatted } from "./Formatted";
import { MessageLog, type MessageLogHandle } from "./MessageLog";
import { NetworkModal } from "./NetworkModal";
import { UserList } from "./UserList";
import { Btn, cx, inputCls } from "./ui";

export function ChatView() {
  const active = useStore((s) => s.active);
  const networks = useStore((s) => s.networks);
  const prompt = useStore((s) => s.nickServPrompt);
  const promptNetwork = networks.find((n) => n.id === prompt?.networkId);
  const net = networks.find((n) => n.id === active?.networkId);
  const ns = useStore((s) => (active ? s.netStates[active.networkId] : undefined));
  const prefs = useStore((s) => s.prefs);
  const customFilterCount = useStore((s) => s.customFilters.count);
  // Without rules, the custom filters hide nothing.
  const filterCount = [prefs.hideAnnounces, !prefs.showEvents, prefs.hideCustomFilters && customFilterCount > 0].filter(Boolean).length;
  const muteEntry = useStore((s) => (active ? s.muted[bufKey(active.networkId, active.target)] : undefined));
  const muted = isMutedEntry(muteEntry);
  const muteRemaining = formatMuteRemaining(muteEntry);
  const keepUnread = useStore((s) => (active ? !!s.keepUnread[bufKey(active.networkId, active.target)] : false));
  const bookmark = useStore((s) => active && s.archiveBookmarks[bufKey(active.networkId, active.target)]);
  const [topicOpen, setTopicOpen] = useState(false);
  const [usersDrawer, setUsersDrawer] = useState(false);
  const [filterOpen, setFilterOpen] = useState(false);
  const filterRef = useRef<HTMLDivElement>(null);
  const logRef = useRef<MessageLogHandle>(null);
  const [hasUnread, setHasUnread] = useState(false);
  const [adding, setAdding] = useState(false);
  const [quickLink, setQuickLink] = useState("");
  const [quickBusy, setQuickBusy] = useState(false);
  const offline = useStore((s) => s.offline);
  const inChat = useStore((s) => s.view === "chat");

  const buf = ns?.buffers.find((b) => b.target.toLowerCase() === active?.target.toLowerCase());
  const unread = (buf?.unread ?? 0) + (buf?.mentions ?? 0);
  const networkId = active?.networkId;
  const target = active?.target;
  useEffect(() => {
    if (!inChat || !networkId || !target || !unread) return;
    const go = () => document.visibilityState === "visible" && markRead(networkId, target);
    go();
    document.addEventListener("visibilitychange", go);
    return () => document.removeEventListener("visibilitychange", go);
  }, [inChat, networkId, target, unread, offline]);

  useEffect(() => {
    setTopicOpen(false);
    setUsersDrawer(false);
    setFilterOpen(false);
  }, [networkId, target]);

  useEffect(() => {
    if (!filterOpen) return;
    const onDown = (e: MouseEvent) => {
      if (filterRef.current && !filterRef.current.contains(e.target as Node)) setFilterOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setFilterOpen(false);
    };
    window.addEventListener("mousedown", onDown);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("mousedown", onDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [filterOpen]);

  const connectFromLink = async (raw: string) => {
    const trimmed = raw.trim();
    if (!trimmed) return;
    const normalized = /^ircs?:\/\//i.test(trimmed) ? trimmed : `irc://${trimmed}`;
    const { urls, requests } = parseSmartPaste(normalized);
    if (!urls.length) {
      toast("error", "Paste a valid link like irc://irc.example.org/chat");
      return;
    }
    const u = urls[0];
    setQuickBusy(true);
    try {
      const existing = networks.find((n) => n.host.toLowerCase() === u.host.toLowerCase());
      if (existing) {
        await api.connect(existing.id);
        for (const ch of u.channels) await api.send(existing.id, STATUS, `/join ${ch}`).catch(() => {});
        toast("success", `Connected to ${existing.name}${u.channels.length ? ` (${u.channels.join(", ")})` : ""}`);
      } else {
        const created = await api.createNetwork({
          name: u.host.replace(/^irc\./i, ""),
          host: u.host,
          port: u.port,
          tls: u.tls,
          rejectUnauthorized: false,
          autoJoin: u.channels,
          autoConnect: true,
        });
        toast("success", `Added ${created.name}${u.channels.length ? ` (${u.channels.join(", ")})` : ""}`);
      }
      if (requests.length) {
        await api.importPaste({ text: trimmed });
        toast("success", `Queued ${requests.length} XDCC pack${requests.length === 1 ? "" : "s"}`);
      }
      setQuickLink("");
    } catch (e) {
      toast("error", errText(e));
    } finally {
      setQuickBusy(false);
    }
  };

  if (!active || !net) {
    return (
      <div className="flex min-h-0 flex-1 flex-col">
        <MobileBar title="webircchat" />
        <div className="flex flex-1 flex-col items-center justify-center gap-4 p-8 text-center">
          <span className="grid h-16 w-16 place-items-center rounded-2xl bg-emerald-500/10 text-emerald-400">
            <MessageSquare size={32} />
          </span>
          <h1 className="text-xl font-semibold text-white">Welcome to webircchat</h1>
          <p className="max-w-md text-sm text-zinc-400">Add an IRC network to start chatting and downloading XDCC packs.</p>
          <Btn kind="primary" onClick={() => setAdding(true)}>
            <Plus size={16} /> Add network
          </Btn>
          <div className="mt-2 flex w-full max-w-md flex-col gap-2">
            <div className="flex items-center gap-3 text-xs text-zinc-500">
              <span className="h-px flex-1 bg-zinc-800" />
              <span>or paste an irc:// link</span>
              <span className="h-px flex-1 bg-zinc-800" />
            </div>
            <form
              className="flex gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                void connectFromLink(quickLink);
              }}
            >
              <input
                className={inputCls}
                value={quickLink}
                onChange={(e) => setQuickLink(e.target.value)}
                placeholder="irc://irc.example.org/chat"
                aria-label="Quick connect via irc:// link"
                disabled={quickBusy}
              />
              <Btn kind="outline" type="submit" disabled={quickBusy || !quickLink.trim()}>
                <Link2 size={15} /> {quickBusy ? "Connecting…" : "Connect"}
              </Btn>
            </form>
          </div>
        </div>
        {adding && <NetworkModal onClose={() => setAdding(false)} />}
      </div>
    );
  }

  const isStatus = active.target === STATUS;
  const chan = isChannel(active.target);
  const showUsers = chan && prefs.userListOpen;
  const title = isStatus ? "*status" : active.target;
  const notJoined = chan && ns?.status === "connected" && !buf?.joined;

  return (
    <div className="flex min-h-0 flex-1">
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="border-b border-zinc-800 bg-zinc-950">
          <div className="flex items-center gap-2 px-3 py-2">
            <button className="rounded p-1.5 text-zinc-300 hover:bg-zinc-800 lg:hidden" onClick={() => setSidebarOpen(true)} aria-label="Open menu">
              <Menu size={18} />
            </button>
            <span className="text-zinc-500">{isStatus ? <Terminal size={16} /> : chan ? <Hash size={16} /> : <UserIcon size={16} />}</span>
            <h1 className="truncate text-base font-semibold text-white">{chan ? title.replace(/^#/, "") : title}</h1>
            <span className="hidden shrink-0 rounded bg-zinc-800 px-1.5 py-0.5 text-[11px] text-zinc-400 sm:inline">{net.name}</span>
            {chan && buf?.topic && (
              <button onClick={() => setTopicOpen((o) => !o)} className="ml-2 flex min-w-0 flex-1 items-center gap-1 text-left text-sm text-zinc-400 hover:text-zinc-200" title="Toggle full topic">
                <span className={cx("min-w-0 flex-1", topicOpen ? "invisible" : "truncate")}>
                  <Formatted text={buf.topic.replace(/[\r\n]+/g, " ")} />
                </span>
                {topicOpen ? <ChevronUp size={14} className="shrink-0" /> : <ChevronDown size={14} className="shrink-0" />}
              </button>
            )}
            <div className="ml-auto flex shrink-0 items-center sm:gap-1">
              {bookmark && (
                <div className="flex items-center rounded bg-amber-400/10 text-amber-300">
                  <button
                    className="flex items-center gap-1 rounded p-1.5 text-xs hover:bg-amber-400/10"
                    aria-label="Bookmark"
                    title={`${bookmark.label} · ${new Date(bookmark.timestamp).toLocaleString()} — ${bookmark.preview}`}
                    onClick={() => logRef.current?.jumpToBookmark()}
                  >
                    <Bookmark size={16} />
                    <span className="hidden sm:inline">Bookmark</span>
                  </button>
                  <button
                    className="rounded px-1 py-1.5 hover:bg-amber-400/10"
                    aria-label="Clear bookmark"
                    title="Clear bookmark"
                    onClick={() => clearArchiveBookmark(active.networkId, active.target)}
                  >
                    <X size={14} />
                  </button>
                </div>
              )}
              {hasUnread && (
                <button
                  className="rounded p-1.5 text-amber-300 hover:bg-zinc-800"
                  onClick={() => logRef.current?.jumpToUnread()}
                  title="Jump to last unread message (since last visit)"
                  aria-label="Jump to last unread"
                >
                  <ArrowUpToLine size={16} />
                </button>
              )}
              <button
                className={cx("rounded p-1.5 hover:bg-zinc-800", prefs.autoScroll ? "bg-emerald-500/15 text-emerald-300" : "text-zinc-400")}
                onClick={() => {
                  setPrefs({ autoScroll: !prefs.autoScroll });
                  if (!prefs.autoScroll) logRef.current?.toBottom();
                }}
                title={
                  prefs.autoScroll
                    ? "Auto-scroll to latest: On — click to pause auto-scroll"
                    : "Auto-scroll to latest: Off — click to auto-scroll on switch and new messages"
                }
                aria-label="Auto-scroll to latest"
                aria-pressed={prefs.autoScroll}
              >
                <ArrowDownToLine size={16} />
              </button>
              <button
                className={cx(
                  "flex items-center gap-1 rounded px-1.5 py-1.5 text-xs hover:bg-zinc-800",
                  keepUnread ? "bg-sky-500/15 text-sky-300" : "text-zinc-400",
                )}
                onClick={() => toggleKeepUnread(active.networkId, active.target)}
                title={
                  keepUnread
                    ? `Protected from Mark all read — click to allow bulk read-marking for ${title}`
                    : `Protect ${title} from Mark all read (keep unread)`
                }
                aria-label={keepUnread ? `Unprotect ${title} from Mark all read` : `Protect ${title} from Mark all read`}
                aria-pressed={keepUnread}
              >
                <Pin size={16} />
                {keepUnread && <span className="hidden sm:inline">Protected</span>}
              </button>
              <button
                className={cx(
                  "flex items-center gap-1 rounded px-1.5 py-1.5 text-xs hover:bg-zinc-800",
                  muted ? "bg-zinc-800/80 text-amber-300" : "text-zinc-400",
                )}
                onClick={() => toggleMute(active.networkId, active.target)}
                title={
                  muted
                    ? `Unmute ${title}${muteRemaining ? ` (${muteRemaining} left)` : ""}`
                    : `Mute ${title} — move to Muted section and hide unread badges (right-click in sidebar for timed mute)`
                }
                aria-label={muted ? `Unmute ${title}` : `Mute ${title}`}
              >
                {muted ? <VolumeX size={16} /> : <Volume2 size={16} />}
                {muted && <span className="hidden sm:inline">{muteRemaining ? `Muted (${muteRemaining})` : "Muted"}</span>}
              </button>
              {chan && (
                <div className="relative" ref={filterRef}>
                  <button
                    className={cx(
                      "flex items-center gap-1 rounded px-1.5 py-1.5 text-xs hover:bg-zinc-800",
                      filterCount ? "text-amber-400" : "text-zinc-400",
                      filterOpen && "bg-zinc-800",
                    )}
                    onClick={() => setFilterOpen((o) => !o)}
                    onContextMenu={(e) => {
                      e.preventDefault();
                      setFilterOpen(true);
                    }}
                    title="Channel filters (XDCC bot announces, joins/parts/quits, custom filters)"
                    aria-label="Channel filters"
                    aria-haspopup="menu"
                    aria-expanded={filterOpen}
                  >
                    <Filter size={16} />
                    {filterCount > 0 && <span className="tabular-nums text-[11px] font-semibold">{filterCount}</span>}
                  </button>
                  {filterOpen && (
                    <div
                      role="menu"
                      aria-label="Channel filters"
                      className="absolute right-0 top-full z-50 mt-1.5 min-w-[250px] rounded-lg border border-zinc-700/80 bg-zinc-900 p-1.5 shadow-2xl"
                    >
                      <div className="px-2.5 py-1 text-[11px] font-semibold uppercase tracking-wider text-zinc-500">
                        Channel filters
                      </div>
                      <button
                        type="button"
                        role="menuitemcheckbox"
                        aria-checked={prefs.hideAnnounces}
                        className="flex w-full items-start gap-2 rounded px-2.5 py-1.5 text-left text-sm text-zinc-200 hover:bg-zinc-800 hover:text-white"
                        onClick={() => setPrefs({ hideAnnounces: !prefs.hideAnnounces })}
                      >
                        <span className="flex-1">
                          <span className="block">Hide XDCC bot announces</span>
                          <span className="block text-[11px] text-zinc-500">Packs stay indexed for Search</span>
                        </span>
                        {prefs.hideAnnounces && <Check size={14} className="mt-0.5 shrink-0 text-emerald-400" />}
                      </button>
                      <button
                        type="button"
                        role="menuitemcheckbox"
                        aria-checked={!prefs.showEvents}
                        className="flex w-full items-start gap-2 rounded px-2.5 py-1.5 text-left text-sm text-zinc-200 hover:bg-zinc-800 hover:text-white"
                        onClick={() => setPrefs({ showEvents: !prefs.showEvents })}
                      >
                        <span className="flex-1">
                          <span className="block">Hide joins, parts &amp; quits</span>
                          <span className="block text-[11px] text-zinc-500">Hides join, part, quit &amp; nick lines</span>
                        </span>
                        {!prefs.showEvents && <Check size={14} className="mt-0.5 shrink-0 text-emerald-400" />}
                      </button>
                      <button
                        type="button"
                        role="menuitemcheckbox"
                        aria-checked={prefs.hideCustomFilters}
                        className="flex w-full items-start gap-2 rounded px-2.5 py-1.5 text-left text-sm text-zinc-200 hover:bg-zinc-800 hover:text-white"
                        onClick={() => setPrefs({ hideCustomFilters: !prefs.hideCustomFilters })}
                      >
                        <span className="flex-1">
                          <span className="block">Hide custom filtered messages</span>
                          <span className="block text-[11px] text-zinc-500">Matches rules in custom-filters.txt</span>
                        </span>
                        {prefs.hideCustomFilters && <Check size={14} className="mt-0.5 shrink-0 text-emerald-400" />}
                      </button>
                    </div>
                  )}
                </div>
              )}
              {chan && (
                <button
                  className={cx("flex items-center gap-1 rounded p-1.5 text-sm hover:bg-zinc-800", (prefs.userListOpen && "text-indigo-300") || "text-zinc-400")}
                  onClick={() => (window.matchMedia("(min-width: 1024px)").matches ? setPrefs({ userListOpen: !prefs.userListOpen }) : setUsersDrawer((o) => !o))}
                  title="Toggle user list"
                  aria-label="Toggle user list"
                >
                  <Users size={16} />
                  <span className="text-xs tabular-nums">{buf?.users.length ?? 0}</span>
                </button>
              )}
              {chan && (
                <Btn kind="ghost" onClick={() => void sendText(active.networkId, active.target, `/part ${active.target}`)} title="Leave channel">
                  <LogOut size={14} /> <span className="hidden sm:inline">Part</span>
                </Btn>
              )}
              {!chan && !isStatus && (
                <Btn kind="ghost" onClick={() => closeQuery(active.networkId, active.target)} title="Close conversation">
                  <X size={14} /> <span className="hidden sm:inline">Close</span>
                </Btn>
              )}
            </div>
          </div>
          {topicOpen && buf?.topic && (
            <div className="max-h-40 overflow-y-auto border-t border-zinc-800/70 bg-zinc-900/50 px-4 py-2 text-sm text-zinc-300 msg-text">
              <Formatted text={buf.topic} />
            </div>
          )}
          {prompt && promptNetwork && (
            <div className="flex flex-wrap items-center gap-2 border-t border-indigo-500/30 bg-indigo-500/10 px-3 py-2 text-sm text-indigo-100">
              <span className="min-w-0 flex-1 basis-48 break-words">
                <strong>{promptNetwork.name} {prompt.channel}</strong> — {prompt.reason}
              </span>
              <Btn kind="indigo" onClick={() => openNickServ(prompt.networkId)}>Open NickServ Helper</Btn>
              <Btn kind="icon" aria-label="Dismiss NickServ prompt" onClick={() => setState({ nickServPrompt: null })}><X size={15} /></Btn>
            </div>
          )}
          {notJoined && (
            <div className="flex flex-wrap items-center gap-2 border-t border-amber-500/30 bg-amber-500/10 px-4 py-1.5 text-xs text-amber-200">
              <span className="min-w-0 flex-1">You are not in this channel. Use /join {active.target}</span>
              <Btn
                kind="primary"
                className="!px-2.5 !py-0.5 text-xs"
                onClick={() => void sendText(active.networkId, STATUS, `/join ${active.target}`)}
              >
                Join {active.target}
              </Btn>
            </div>
          )}
          {ns && ns.status !== "connected" && (
            <div className="border-t border-zinc-800 bg-zinc-900 px-4 py-1.5 text-xs text-zinc-400">
              {ns.status === "disconnected" ? "Disconnected." : "Connecting…"} Use the plug button in the sidebar to {ns.status === "disconnected" ? "connect" : "disconnect"}.
            </div>
          )}
        </header>

        <MessageLog ref={logRef} onUnreadChange={setHasUnread} networkId={active.networkId} target={active.target} ownNick={ns?.nick ?? net.nick} />
        <Composer networkId={active.networkId} target={active.target} />
      </div>

      {showUsers && (
        <div className="hidden w-56 shrink-0 border-l border-zinc-800 lg:block xl:w-60">
          <UserList networkId={active.networkId} target={active.target} onClose={() => setPrefs({ userListOpen: false })} />
        </div>
      )}
      {usersDrawer && chan && (
        <div className="fixed inset-0 z-30 flex justify-end bg-black/60 lg:hidden" onClick={() => setUsersDrawer(false)}>
          <div className="h-full w-64 max-w-[80vw] border-l border-zinc-800" onClick={(e) => e.stopPropagation()}>
            <UserList networkId={active.networkId} target={active.target} onClose={() => setUsersDrawer(false)} />
          </div>
        </div>
      )}
    </div>
  );
}

export function MobileBar({ title }: { title: string }) {
  return (
    <div className="flex items-center gap-2 border-b border-zinc-800 bg-zinc-950 px-3 py-2 lg:hidden">
      <button className="rounded p-1.5 text-zinc-300 hover:bg-zinc-800" onClick={() => setSidebarOpen(true)} aria-label="Open menu">
        <Menu size={18} />
      </button>
      <span className="text-base font-semibold text-white">{title}</span>
    </div>
  );
}
