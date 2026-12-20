import { Fragment, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { ArrowDown, History, Loader2 } from "lucide-react";
import type { Message } from "@webircchat/shared";
import { dayKey, isChannel } from "../lib/format";
import { bufKey, loadHistory, useStore } from "../lib/store";
import { MessageRow } from "./MessageRow";

const EMPTY: Message[] = [];
const EVENT_TYPES = new Set(["join", "part", "quit", "nick"]);
const ANNOUNCE_RE = /\b(?:total offered:|to request a file,? type|packs offered|xdcc\s+(?:send|list|info)|bandwidth usage:|slots open)\b/i;
const isXdccAnnounce = (m: Message) =>
  (m.type === "privmsg" || m.type === "notice") &&
  (m.detectedPacks.length > 0 || ANNOUNCE_RE.test(m.text.replace(/\x03\d{0,2}(?:,\d{1,2})?|[\x00-\x1f]/g, "")));

export function MessageLog({ networkId, target, ownNick }: { networkId: string; target: string; ownNick: string }) {
  const key = bufKey(networkId, target);
  const all = useStore((s) => s.messages[key]) ?? EMPTY;
  const hist = useStore((s) => s.history[key]);
  const showEvents = useStore((s) => s.prefs.showEvents);
  const hideAnnounces = useStore((s) => s.prefs.hideAnnounces);
  const mono = useStore((s) => s.prefs.monospace);
  const chan = isChannel(target);
  const msgs = useMemo(
    () =>
      all.filter(
        (m) => (showEvents || !EVENT_TYPES.has(m.type)) && (!chan || !hideAnnounces || !isXdccAnnounce(m)),
      ),
    [all, showEvents, hideAnnounces, chan],
  );

  const ref = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const anchor = useRef<{ h: number; top: number } | null>(null);
  const prev = useRef<{ key: string; first: number; last: number; len: number }>({ key: "", first: 0, last: 0, len: 0 });
  const [away, setAway] = useState(false);
  const [fresh, setFresh] = useState(0);

  useEffect(() => {
    void loadHistory(networkId, target);
  }, [networkId, target, hist?.loaded]);

  const toBottom = useCallback((smooth = false) => {
    const el = ref.current;
    if (!el) return;
    el.scrollTo({ top: el.scrollHeight, behavior: smooth ? "smooth" : "auto" });
    stick.current = true;
    setAway(false);
    setFresh(0);
  }, []);

  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const p = prev.current;
    const first = msgs[0]?.id ?? 0;
    const last = msgs[msgs.length - 1]?.id ?? 0;
    if (p.key !== key) {
      // buffer switched
      stick.current = true;
      el.scrollTop = el.scrollHeight;
      setAway(false);
      setFresh(0);
    } else if (anchor.current && first !== p.first) {
      // older messages were prepended: keep the viewport where it was
      el.scrollTop = anchor.current.top + (el.scrollHeight - anchor.current.h);
      anchor.current = null;
    } else if (last !== p.last) {
      if (stick.current) el.scrollTop = el.scrollHeight;
      else setFresh((n) => n + Math.max(1, msgs.length - p.len));
    }
    prev.current = { key, first, last, len: msgs.length };
  }, [msgs, key]);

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

  const onScroll = () => {
    const el = ref.current;
    if (!el) return;
    const near = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
    stick.current = near;
    if (near) {
      setAway(false);
      setFresh(0);
    } else setAway(true);
  };

  const older = () => {
    const el = ref.current;
    if (el) anchor.current = { h: el.scrollHeight, top: el.scrollTop };
    void loadHistory(networkId, target, true);
  };

  return (
    <div className="relative min-h-0 flex-1">
      <div ref={ref} onScroll={onScroll} className="absolute inset-0 overflow-y-auto overflow-x-hidden py-2">
        <div className="px-3 pb-2 text-center">
          {hist?.loading ? (
            <span className="inline-flex items-center gap-1.5 text-xs text-zinc-500">
              <Loader2 size={12} className="animate-spin" /> Loading…
            </span>
          ) : hist?.more ? (
            <button onClick={older} className="inline-flex items-center gap-1.5 rounded-full border border-zinc-700 px-3 py-1 text-xs text-zinc-300 hover:bg-zinc-800">
              <History size={12} /> Load older messages
            </button>
          ) : msgs.length > 0 ? (
            <span className="text-xs text-zinc-600">— beginning of history —</span>
          ) : null}
        </div>
        {msgs.length === 0 && hist?.loaded && <p className="px-6 py-10 text-center text-sm text-zinc-600">No messages yet.</p>}
        {msgs.map((m, i) => {
          const newDay = i === 0 || dayKey(msgs[i - 1].timestamp) !== dayKey(m.timestamp);
          return (
            <Fragment key={m.id}>
              {newDay && (
                <div className="my-2 flex items-center gap-3 px-3 text-[11px] font-medium uppercase tracking-wider text-zinc-600">
                  <span className="h-px flex-1 bg-zinc-800" />
                  {new Date(m.timestamp).toLocaleDateString(undefined, { weekday: "short", year: "numeric", month: "short", day: "numeric" })}
                  <span className="h-px flex-1 bg-zinc-800" />
                </div>
              )}
              <MessageRow m={m} own={ownNick} mono={mono} />
            </Fragment>
          );
        })}
      </div>
      {away && (
        <button
          onClick={() => toBottom(true)}
          className="absolute bottom-3 left-1/2 flex -translate-x-1/2 items-center gap-1.5 rounded-full bg-indigo-600 px-3.5 py-1.5 text-xs font-medium text-white shadow-lg shadow-black/40 hover:bg-indigo-500"
        >
          <ArrowDown size={14} /> {fresh > 0 ? `${fresh} new — Jump to latest` : "Jump to latest"}
        </button>
      )}
    </div>
  );
}
