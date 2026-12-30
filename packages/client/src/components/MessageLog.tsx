import { forwardRef, Fragment, useCallback, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Archive, ArrowDown, Bookmark, History, Loader2 } from "lucide-react";
import type { Message } from "@webircchat/shared";
import { dayKey } from "../lib/format";
import {
  bufKey, getState, jumpToArchiveBookmark, loadArchive, loadArchiveInfo, loadHistory, messageFilter, nextArchive,
  ownNicks, setArchiveBookmark, toast, unloadArchive, useStore, type ArchiveBookmark, type OpenArchive,
} from "../lib/store";
import { MessageRow } from "./MessageRow";

const EMPTY: Message[] = [];

/** Pages fetched at most to find where the previous visit ended. */
const MAX_JUMP_PAGES = 5;

/** Distance from the top at which an open archive loads its next page. */
const NEAR_TOP = 120;

const archiveLabel = (index: number) => (index ? `Deep Archive (.${index}.gz)` : "Text Archive (.txt)");

export interface MessageLogHandle {
  jumpToUnread: () => void;
  jumpToBookmark: () => void;
  toBottom: () => void;
}
interface Props {
  networkId: string;
  target: string;
  ownNick: string;
  /** Reports whether there is something to jump to. Must be stable. */
  onUnreadChange: (hasUnread: boolean) => void;
}

export const MessageLog = forwardRef<MessageLogHandle, Props>(function MessageLog({ networkId, target, ownNick, onUnreadChange }, handle) {
  const key = bufKey(networkId, target);
  const all = useStore((s) => s.messages[key]) ?? EMPTY;
  const hist = useStore((s) => s.history[key]);
  const archive = useStore((s) => s.archive[key]);
  const bookmark = useStore((s) => s.archiveBookmarks[key]);
  const prefs = useStore((s) => s.prefs);
  const { showEvents, hideAnnounces, hideCustomFilters } = prefs;
  const customFilters = useStore((s) => s.customFilters);
  const own = useStore((s) => ownNicks(s, networkId));
  const autoScroll = useStore((s) => s.prefs.autoScroll);
  const shown = useStore((s) => s.view === "chat");
  const afterId = useStore((s) => (s.visitReadMarker?.key === key ? s.visitReadMarker.afterId : undefined));
  const offline = useStore((s) => s.offline);
  const mono = useStore((s) => s.prefs.monospace);
  const filter = useMemo(
    () => messageFilter({ prefs, customFilters }, own, target),
    [showEvents, hideAnnounces, hideCustomFilters, customFilters, own, target],
  );
  const msgs = useMemo(() => all.filter(filter.visible), [all, filter]);

  // First visible message after the previous visit. All of them may be new when
  // the visit ended before the oldest loaded message.
  const oldest = all.find((m) => m.id > 0)?.id;
  const firstUnreadId = afterId === undefined ? undefined : msgs.find((m) => m.id > afterId)?.id;
  const olderUnread = afterId !== undefined && oldest !== undefined && oldest > afterId && !!hist?.loaded && hist.more;
  const showDivider = afterId !== undefined && oldest !== undefined && (all[0].id <= afterId || !!hist?.more);
  const hasUnread = firstUnreadId !== undefined || olderUnread;
  useEffect(() => onUnreadChange(hasUnread), [hasUnread, onUnreadChange]);

  const ref = useRef<HTMLDivElement>(null);
  const divider = useRef<HTMLDivElement>(null);
  /** The viewport is at the bottom. */
  const stick = useRef(true);
  const returning = useRef(false);
  const newerButton = useRef<HTMLButtonElement>(null);
  const [destination, setDestination] = useState<{ key: string; id: number; bookmark: ArchiveBookmark }>();
  /** Set while a new visit waits for its history, so its start position is applied again. */
  const opening = useRef<{ requested: boolean } | null>(null);
  const jumping = useRef(false);
  const anchor = useRef<{ h: number; top: number } | null>(null);
  const prev = useRef<{ key: string; first: number; last: number; len: number }>({ key: "", first: 0, last: 0, len: 0 });
  const [away, setAway] = useState(false);
  const [fresh, setFresh] = useState(0);
  const [jumpTick, setJumpTick] = useState(0);

  useEffect(() => {
    void loadHistory(networkId, target);
  }, [networkId, target, hist?.loaded, offline, filter]);

  // Look for archives once the saved history is loaded to the top.
  const complete = !!hist?.loaded && !hist.loading && !hist.more;
  const unknown = !archive;
  useEffect(() => {
    if (complete && shown && !offline) void loadArchiveInfo(networkId, target);
  }, [networkId, target, complete, unknown, shown, offline]);
  const openFile = archive?.opened.at(-1);
  const next = complete || openFile ? nextArchive(archive) : undefined;

  const toBottom = useCallback((smooth = false) => {
    const el = ref.current;
    if (!el) return;
    el.scrollTo({ top: el.scrollHeight, behavior: smooth ? "smooth" : "auto" });
    stick.current = true;
    setAway(false);
    setFresh(0);
  }, []);

  const toUnread = (smooth = false) => {
    const el = ref.current;
    if (!el) return;
    const mark = divider.current;
    // Without a divider, every message is unread. Otherwise keep a little context above it.
    const top = mark ? el.scrollTop + mark.getBoundingClientRect().top - el.getBoundingClientRect().top - 40 : 0;
    el.scrollTo({ top: Math.max(0, top), behavior: smooth ? "smooth" : "auto" });
  };

  const onScroll = () => {
    const el = ref.current;
    if (!el) return;
    // Paused auto-scroll never follows, so even one hidden line counts as away.
    stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < (autoScroll ? 80 : 4);
    setAway(!stick.current);
    if (stick.current) setFresh(0);
    // Keep the position that the user scrolls to while an older page loads.
    if (anchor.current) anchor.current = { h: el.scrollHeight, top: el.scrollTop };
    if (!opening.current) continueArchive();
  };

  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (!shown) {
      // Another view hides the log. Coming back is a new visit.
      prev.current.key = "";
      return;
    }
    const p = prev.current;
    const first = msgs[0]?.id ?? 0;
    const last = msgs[msgs.length - 1]?.id ?? 0;
    // A missing history entry also means that the cache was flushed.
    if (p.key !== key || (!hist && !opening.current)) {
      opening.current = { requested: false };
      anchor.current = null;
      setFresh(0);
    }
    if (returning.current) {
      returning.current = false;
      toBottom(true);
    } else if (opening.current) {
      if (!autoScroll && firstUnreadId !== undefined) {
        toUnread();
        onScroll();
      } else toBottom();
      if (hist?.loading) opening.current.requested = true;
      else if (hist?.loaded || opening.current.requested) opening.current = null;
    } else if (anchor.current && !hist?.loading && !archive?.loading) {
      // older messages were prepended: keep the viewport where it was
      if (first !== p.first) el.scrollTop = anchor.current.top + (el.scrollHeight - anchor.current.h);
      anchor.current = null;
    } else if (first !== p.first || last !== p.last || msgs.length !== p.len) {
      const added = last > p.last ? msgs.filter((m) => m.id > 0 && m.id > p.last).length : 0;
      if (stick.current && (autoScroll || !added)) el.scrollTop = el.scrollHeight;
      else if (added && el.scrollHeight - el.scrollTop - el.clientHeight >= 4) {
        stick.current = false;
        setAway(true);
        setFresh((n) => n + added);
      }
      // Rows added below while an older page loads must not shift its position.
      if (anchor.current) anchor.current = { h: el.scrollHeight, top: el.scrollTop };
    }
    prev.current = { key, first, last, len: msgs.length };
  }, [msgs, key, shown, hist, archive]);

  // A page can be too short to scroll.
  useEffect(() => {
    if (shown && !opening.current) continueArchive();
  }, [archive, shown]);

  // Runs once the pages loaded by jumpToUnread are rendered.
  useLayoutEffect(() => {
    if (jumpTick) toUnread(true);
  }, [jumpTick]);

  // Keep pinned to the bottom when the viewport itself resizes (keyboard, window).
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => {
      if (stick.current) el.scrollTop = el.scrollHeight;
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const older = () => {
    const el = ref.current;
    if (el) anchor.current = { h: el.scrollHeight, top: el.scrollTop };
    return loadHistory(networkId, target, true);
  };
  /** `unlock` confirms opening the next archive file. */
  const olderArchive = (unlock = false) => {
    const el = ref.current;
    if (!el || anchor.current) return;
    anchor.current = { h: el.scrollHeight, top: el.scrollTop };
    void loadArchive(networkId, target, unlock ? "unlock" : "older");
    if (!getState().archive[key]?.loading) anchor.current = null;
  };
  /** Loads the rest of an open archive file as the user scrolls up. */
  function continueArchive() {
    const el = ref.current;
    const a = getState().archive[key];
    if (!el || !a || a.loading || a.failed || jumping.current) return;
    if (el.scrollTop < NEAR_TOP && a.opened.at(-1)?.hasMore) olderArchive();
    else if (newerButton.current && a.opened[0]?.newerOffset) {
      const distance = newerButton.current.getBoundingClientRect().top - el.getBoundingClientRect().top;
      if (distance >= 0 && distance < el.clientHeight + NEAR_TOP) void loadArchive(networkId, target, "newer");
    }
  }

  const jumpToUnread = async () => {
    const visit = getState().visitReadMarker;
    if (!visit || jumping.current) return;
    jumping.current = true;
    stick.current = false;
    try {
      for (let page = 0; page < MAX_JUMP_PAGES; page++) {
        const s = getState();
        const from = s.messages[key]?.find((m) => m.id > 0)?.id;
        if (from === undefined || from <= visit.afterId || !s.history[key]?.more) break;
        await older();
        const now = getState();
        if (now.visitReadMarker !== visit) return;
        if (now.messages[key]?.find((m) => m.id > 0)?.id === from) break; // failed
      }
    } finally {
      jumping.current = false;
    }
    setJumpTick((n) => n + 1);
  };
  const jumpToBookmark = async () => {
    if (!bookmark || jumping.current || hist?.loading) return;
    jumping.current = true;
    try {
      if (bookmark.tier === "live") {
        const id = bookmark.messageId;
        for (let page = 0; ; page++) {
          const s = getState();
          if (s.archiveBookmarks[key] !== bookmark || prev.current.key !== key) return;
          const rows = s.messages[key] ?? [];
          if (rows.some((m) => m.id === id)) {
            setDestination({ key, id, bookmark });
            return;
          }
          const first = rows.find((m) => m.id > 0)?.id;
          if (!s.history[key]?.more || first === undefined || first <= id) {
            toast("info", "Bookmarked message is no longer available in recent chat or is hidden by filters.");
            return;
          }
          if (page >= MAX_JUMP_PAGES || s.offline) {
            toast("info", "Bookmark is further back. Try again to load more history.");
            return;
          }
          await older();
          if (getState().messages[key]?.find((m) => m.id > 0)?.id === first) {
            toast("info", "Could not load older messages for this bookmark.");
            return;
          }
        }
      }
      const id = await jumpToArchiveBookmark(networkId, target);
      if (id !== undefined && getState().archiveBookmarks[key] === bookmark) setDestination({ key, id, bookmark });
    } finally {
      jumping.current = false;
    }
  };

  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || !shown || destination?.key !== key) return;
    const row = el.querySelector<HTMLElement>(`[data-message-id="${destination.id}"]`);
    if (!row) {
      toast("info", "Bookmarked message is hidden by your chat filters.");
      return;
    }
    stick.current = false;
    const top = el.scrollTop + row.getBoundingClientRect().top - el.getBoundingClientRect().top;
    el.scrollTo({ top, behavior: "smooth" });
  }, [destination]);

  useImperativeHandle(handle, () => ({
    jumpToUnread: () => void jumpToUnread(),
    jumpToBookmark: () => void jumpToBookmark(),
    toBottom: () => toBottom(),
  }));

  const fileOf = (m: Message) => m.id < 0 ? archive?.opened.filter((f) => m.id <= f.endId).at(-1) : undefined;
  const lastFile = msgs.length ? fileOf(msgs[msgs.length - 1]) : undefined;
  const markedId = destination?.bookmark === bookmark ? destination?.id : bookmark?.messageId;

  const bookmarkHere = () => {
    const el = ref.current;
    if (!el) return;
    const top = el.getBoundingClientRect().top;
    const row = Array.from(el.querySelectorAll<HTMLElement>("[data-message-id]")).find((r) => {
      const rect = r.getBoundingClientRect();
      return rect.bottom > top && rect.top < top + el.clientHeight;
    });
    const id = Number(row?.dataset.messageId);
    const m = msgs.find((m) => m.id === id);
    if (m && m.id > 0) {
      setArchiveBookmark(networkId, target, {
        tier: "live", index: 0, offset: 0, label: "Recent chat",
        messageId: m.id, timestamp: m.timestamp, preview: m.text.slice(0, 100),
      });
      toast("success", "Chat bookmark saved");
      return;
    }
    const file = m && fileOf(m);
    if (!m || !file) return toast("info", "Scroll to a message to bookmark it.");
    setArchiveBookmark(networkId, target, {
      tier: file.index ? "gz" : "txt", index: file.index, offset: file.endId - m.id, label: file.label,
      messageId: m.id, timestamp: m.timestamp, preview: m.text.slice(0, 100),
    });
    toast("success", "Archive bookmark saved — cached for up to 15 min after last use.");
  };

  const latest = () => {
    if (!openFile) return toBottom(true);
    anchor.current = null;
    returning.current = true;
    unloadArchive(networkId, target);
  };

  // A deep bookmark can skip newer files and unread pages of saved history.
  const newestFile = archive?.opened[0];
  const skippedHistory = hist?.more || (newestFile && newestFile.index > 0 &&
    (archive?.info.hasTxt || archive?.info.deepArchives.some((f) => f.index < newestFile.index)));
  const archiveDivider = (file: OpenArchive) => (
    <>
      {file.newerOffset > 0 && (
        <button
          data-newer-archive
          ref={newerButton}
          className="mx-auto block rounded px-3 py-1 text-xs text-sky-300 hover:bg-zinc-800"
          disabled={archive?.loading}
          onClick={() => void loadArchive(networkId, target, "newer")}
        >
          Load newer archive messages
        </button>
      )}
      <ArchiveDivider index={file.index} />
      {file === newestFile && skippedHistory && (
        <p className="my-1 text-center text-xs text-zinc-500">Some newer history is not loaded.</p>
      )}
    </>
  );

  return (
    <div className="relative min-h-0 flex-1">
      <div ref={ref} onScroll={onScroll} className={`absolute inset-0 overflow-y-auto overflow-x-hidden py-2${openFile ? " pb-24 sm:pb-14" : ""}`}>
        <div className="px-3 pb-2 text-center">
          {hist?.loading ? (
            <span className="inline-flex items-center gap-1.5 text-xs text-zinc-500">
              <Loader2 size={12} className="animate-spin" /> Loading…
            </span>
          ) : hist?.more && !openFile ? (
            <button onClick={older} className="inline-flex items-center gap-1.5 rounded-full border border-zinc-700 px-3 py-1 text-xs text-zinc-300 hover:bg-zinc-800">
              <History size={12} /> Load older messages
            </button>
          ) : archive?.loading || (openFile?.hasMore && !archive?.failed) ? (
            <span className="inline-flex items-center gap-1.5 text-xs text-zinc-500">
              <Loader2 size={12} className="animate-spin" /> Loading archive…
            </span>
          ) : openFile?.hasMore ? (
            <button onClick={() => olderArchive()} className="inline-flex items-center gap-1.5 rounded-full border border-zinc-700 px-3 py-1 text-xs text-zinc-300 hover:bg-zinc-800">
              <Archive size={12} /> Retry loading archive
            </button>
          ) : next !== undefined ? (
            <button onClick={() => olderArchive(true)} className="inline-flex items-center gap-1.5 rounded-full border border-amber-400/40 px-3 py-1 text-xs text-amber-200/90 hover:bg-zinc-800">
              <Archive size={12} />
              {next === 0
                ? "Load from text archive (.txt) — Caution: slower"
                : openFile?.index
                  ? `Load next deep archive (.${next}.gz) — Caution: slower`
                  : `Load from deep archive (.${next}.gz) — Caution: slower (decompressing older logs)`}
            </button>
          ) : msgs.length > 0 && archive ? (
            <span className="text-xs text-zinc-600">— beginning of history —</span>
          ) : null}
        </div>
        {msgs.length === 0 && hist?.loaded && <p className="px-6 py-10 text-center text-sm text-zinc-600">No messages yet.</p>}
        {msgs.map((m, i) => {
          const newDay = i === 0 || dayKey(msgs[i - 1].timestamp) !== dayKey(m.timestamp);
          // Below the rows of an archive file, name the file they came from.
          const file = i > 0 && msgs[i - 1].id < 0 ? fileOf(msgs[i - 1]) : undefined;
          return (
            <Fragment key={m.id}>
              {file && file !== fileOf(m) && archiveDivider(file)}
              {newDay && (
                <div className="my-2 flex items-center gap-3 px-3 text-[11px] font-medium uppercase tracking-wider text-zinc-600">
                  <span className="h-px flex-1 bg-zinc-800" />
                  {new Date(m.timestamp).toLocaleDateString(undefined, { weekday: "short", year: "numeric", month: "short", day: "numeric" })}
                  <span className="h-px flex-1 bg-zinc-800" />
                </div>
              )}
              {showDivider && m.id === firstUnreadId && (
                <div
                  ref={divider}
                  data-unread-marker
                  role="separator"
                  className="my-1.5 flex items-center gap-3 px-3 text-[11px] font-medium text-amber-300/80"
                >
                  <span className="h-px flex-1 bg-amber-400/25" />
                  New since last visit
                  <span className="h-px flex-1 bg-amber-400/25" />
                </div>
              )}
              <div data-message-id={m.id} className={m.id === markedId ? "relative bg-amber-400/10" : undefined}>
                {m.id === markedId && <Bookmark aria-label="Bookmarked message" size={12} className="absolute left-0 top-1 text-amber-300" />}
                <MessageRow m={m} own={ownNick} mono={mono} />
              </div>
            </Fragment>
          );
        })}
        {lastFile && archiveDivider(lastFile)}
      </div>
      {(away || openFile) && (
        <div className="absolute bottom-3 left-1/2 flex w-max max-w-[95%] -translate-x-1/2 flex-wrap justify-center gap-1.5">
          <button onClick={bookmarkHere} className="flex items-center gap-1.5 rounded-full bg-zinc-800 px-3 py-1.5 text-xs font-medium text-amber-300 shadow-lg hover:bg-zinc-700">
            <Bookmark size={14} /> Bookmark here
          </button>
          <button onClick={latest} className="flex items-center gap-1.5 rounded-full bg-indigo-600 px-3.5 py-1.5 text-xs font-medium text-white shadow-lg shadow-black/40 hover:bg-indigo-500">
            <ArrowDown size={14} />
            {fresh > 0 && `${fresh} new — `}{openFile ? "Unload archive & jump to latest" : "Jump to latest"}
          </button>
        </div>
      )}
    </div>
  );
});

function ArchiveDivider({ index }: { index: number }) {
  return (
    <div data-archive-divider role="separator" className="my-2 flex items-center gap-3 px-3 text-[11px] font-medium text-sky-300/70">
      <span className="h-px flex-1 bg-sky-400/20" />
      {archiveLabel(index)}
      <span className="h-px flex-1 bg-sky-400/20" />
    </div>
  );
}
