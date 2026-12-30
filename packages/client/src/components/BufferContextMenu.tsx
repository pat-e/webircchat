import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  Check,
  CheckCheck,
  ChevronRight,
  Copy,
  Eraser,
  FileDown,
  Filter,
  LogOut,
  Pin,
  Volume2,
  VolumeX,
  X,
} from "lucide-react";
import type { MuteEntry } from "@webircchat/shared";
import { isChannel } from "../lib/format";
import {
  clearChat,
  closeQuery,
  exportChatlog,
  formatMuteRemaining,
  isMutedEntry,
  markRead,
  MUTE_OPTIONS,
  muteBuffer,
  sendText,
  setPrefs,
  STATUS,
  toast,
  toggleKeepUnread,
  unmuteBuffer,
  useStore,
} from "../lib/store";
import { cx } from "./ui";

export interface BufferMenuState {
  networkId: string;
  target: string;
  joined: boolean;
  hasUnread: boolean;
  muteEntry?: MuteEntry;
  keepUnread: boolean;
  selectedText: string;
  x: number;
  y: number;
}

async function copyText(text: string, label: string) {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
    } else {
      const ta = document.createElement("textarea");
      ta.value = text;
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      ta.select();
      document.execCommand("copy");
      ta.remove();
    }
    toast("success", `Copied ${label}`);
  } catch {
    toast("error", "Could not copy to clipboard");
  }
}

export function BufferContextMenu({ menu, onClose }: { menu: BufferMenuState; onClose: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  const subRef = useRef<HTMLDivElement>(null);
  const prefs = useStore((s) => s.prefs);
  const [pos, setPos] = useState({ left: menu.x, top: menu.y });
  const [subOpen, setSubOpen] = useState<"mute" | "filter" | null>(null);
  const [flipLeft, setFlipLeft] = useState(false);
  const [subTopOffset, setSubTopOffset] = useState<number>(0);
  const muted = isMutedEntry(menu.muteEntry);
  const remaining = formatMuteRemaining(menu.muteEntry);
  const isStatus = menu.target === STATUS;
  const chan = isChannel(menu.target);
  const displayName = isStatus ? "*status" : menu.target;
  const hasCustomFilters = useStore((s) => s.customFilters.count > 0);
  const filtersActive = prefs.hideAnnounces || !prefs.showEvents || (prefs.hideCustomFilters && hasCustomFilters);

  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const pad = 8;
    const left = Math.max(pad, Math.min(menu.x, window.innerWidth - rect.width - pad));
    const top = Math.max(pad, Math.min(menu.y, window.innerHeight - rect.height - pad));
    setPos({ left, top });
    setFlipLeft(left + rect.width + 245 > window.innerWidth);
  }, [menu.x, menu.y]);

  useLayoutEffect(() => {
    if (!subOpen) {
      setSubTopOffset(0);
      return;
    }
    const sub = subRef.current;
    const parent = sub?.parentElement;
    if (!sub || !parent) return;
    const pad = 8;
    const pRect = parent.getBoundingClientRect();
    const sRect = sub.getBoundingClientRect();
    const overflowBottom = pRect.top + sRect.height - (window.innerHeight - pad);
    if (overflowBottom > 0) {
      // Shift upward so the submenu stays fully inside the viewport (never clipping off the bottom or top).
      const clampedTop = Math.max(pad, window.innerHeight - pad - sRect.height);
      setSubTopOffset(clampedTop - pRect.top);
    } else {
      setSubTopOffset(0);
    }
  }, [subOpen, pos]);

  useEffect(() => {
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) onClose();
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    const onScroll = () => onClose();
    window.addEventListener("mousedown", onDown);
    window.addEventListener("keydown", onKey);
    window.addEventListener("resize", onScroll);
    return () => {
      window.removeEventListener("mousedown", onDown);
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("resize", onScroll);
    };
  }, [onClose]);

  const itemCls =
    "flex w-full items-center gap-2 rounded px-2.5 py-1.5 text-left text-sm text-zinc-200 hover:bg-zinc-800 hover:text-white";

  return (
    <div
      ref={ref}
      role="menu"
      aria-label={`Options for ${displayName}`}
      style={{ left: pos.left, top: pos.top }}
      className="fixed z-50 min-w-[224px] rounded-lg border border-zinc-700/80 bg-zinc-900 p-1.5 shadow-2xl"
    >
      {menu.selectedText && (
        <button
          type="button"
          role="menuitem"
          className={itemCls}
          onClick={() => {
            void copyText(menu.selectedText, "selected text");
            onClose();
          }}
        >
          <Copy size={14} className="shrink-0 text-zinc-400" />
          <span className="truncate">Copy selected text</span>
        </button>
      )}
      <button
        type="button"
        role="menuitem"
        className={itemCls}
        onClick={() => {
          void copyText(displayName, displayName);
          onClose();
        }}
      >
        <Copy size={14} className="shrink-0 text-zinc-400" />
        <span className="truncate">Copy {displayName}</span>
      </button>

      {menu.hasUnread && (
        <button
          type="button"
          role="menuitem"
          className={itemCls}
          onClick={() => {
            markRead(menu.networkId, menu.target);
            onClose();
          }}
        >
          <CheckCheck size={14} className="shrink-0 text-zinc-400" />
          <span>Mark as read</span>
        </button>
      )}

      <div className="my-1 h-px bg-zinc-800" />

      <button
        type="button"
        role="menuitemcheckbox"
        aria-checked={menu.keepUnread}
        className={itemCls}
        onClick={() => {
          toggleKeepUnread(menu.networkId, menu.target);
          onClose();
        }}
      >
        <Pin size={14} className={cx("shrink-0", menu.keepUnread ? "text-sky-400" : "text-zinc-400")} />
        <span className="flex-1">Protect from Mark all read</span>
        {menu.keepUnread && <Check size={14} className="shrink-0 text-sky-400" />}
      </button>

      {muted && (
        <button
          type="button"
          role="menuitem"
          className={itemCls}
          onClick={() => {
            unmuteBuffer(menu.networkId, menu.target);
            onClose();
          }}
        >
          <Volume2 size={14} className="shrink-0 text-emerald-400" />
          <span className="flex-1">Unmute</span>
          {remaining && <span className="text-[11px] text-zinc-500">{remaining} left</span>}
        </button>
      )}

      {chan && (
        <div
          className="relative"
          onMouseEnter={() => setSubOpen("filter")}
          onMouseLeave={() => setSubOpen((cur) => (cur === "filter" ? null : cur))}
        >
          <button
            type="button"
            role="menuitem"
            aria-haspopup="menu"
            aria-expanded={subOpen === "filter"}
            className={cx(itemCls, subOpen === "filter" && "bg-zinc-800 text-white")}
            onClick={() => setSubOpen((cur) => (cur === "filter" ? null : "filter"))}
          >
            <Filter size={14} className={cx("shrink-0", filtersActive ? "text-amber-400" : "text-zinc-400")} />
            <span className="flex-1">Filter</span>
            <ChevronRight size={14} className="shrink-0 text-zinc-500" />
          </button>

          {subOpen === "filter" && (
            <div
              ref={subRef}
              style={{ top: subTopOffset }}
              className={cx(
                "absolute z-50",
                flipLeft ? "right-full pr-1" : "left-full pl-1",
              )}
            >
              <div
                role="menu"
                aria-label="Channel filters"
                className="min-w-[235px] rounded-lg border border-zinc-700/80 bg-zinc-900 p-1.5 shadow-2xl"
              >
                <button
                  type="button"
                  role="menuitemcheckbox"
                  aria-checked={prefs.hideAnnounces}
                  className={itemCls}
                  onClick={() => setPrefs({ hideAnnounces: !prefs.hideAnnounces })}
                >
                  <span className="flex-1">Hide XDCC bot announces</span>
                  {prefs.hideAnnounces && <Check size={14} className="shrink-0 text-emerald-400" />}
                </button>
                <button
                  type="button"
                  role="menuitemcheckbox"
                  aria-checked={!prefs.showEvents}
                  className={itemCls}
                  onClick={() => setPrefs({ showEvents: !prefs.showEvents })}
                >
                  <span className="flex-1">Hide joins, parts &amp; quits</span>
                  {!prefs.showEvents && <Check size={14} className="shrink-0 text-emerald-400" />}
                </button>
                <button
                  type="button"
                  role="menuitemcheckbox"
                  aria-checked={prefs.hideCustomFilters}
                  title="Matches rules in custom-filters.txt"
                  className={itemCls}
                  onClick={() => setPrefs({ hideCustomFilters: !prefs.hideCustomFilters })}
                >
                  <span className="flex-1">Hide custom filtered messages</span>
                  {prefs.hideCustomFilters && <Check size={14} className="shrink-0 text-emerald-400" />}
                </button>
              </div>
            </div>
          )}
        </div>
      )}

      <div
        className="relative"
        onMouseEnter={() => setSubOpen("mute")}
        onMouseLeave={() => setSubOpen((cur) => (cur === "mute" ? null : cur))}
      >
        <button
          type="button"
          role="menuitem"
          aria-haspopup="menu"
          aria-expanded={subOpen === "mute"}
          className={cx(itemCls, subOpen === "mute" && "bg-zinc-800 text-white")}
          onClick={() => setSubOpen((cur) => (cur === "mute" ? null : "mute"))}
        >
          <VolumeX size={14} className={cx("shrink-0", muted ? "text-amber-400" : "text-zinc-400")} />
          <span className="flex-1">{muted ? "Mute duration" : "Mute"}</span>
          <ChevronRight size={14} className="shrink-0 text-zinc-500" />
        </button>

        {subOpen === "mute" && (
          <div
            ref={subRef}
            style={{ top: subTopOffset }}
            className={cx(
              "absolute z-50",
              flipLeft ? "right-full pr-1" : "left-full pl-1",
            )}
          >
            <div
              role="menu"
              aria-label="Mute duration"
              className="min-w-[205px] rounded-lg border border-zinc-700/80 bg-zinc-900 p-1.5 shadow-2xl"
            >
              {MUTE_OPTIONS.map((opt) => {
                const selected = muted && menu.muteEntry?.preset === opt.preset;
                return (
                  <button
                    key={opt.preset}
                    type="button"
                    role="menuitemradio"
                    aria-checked={selected}
                    className={itemCls}
                    onClick={() => {
                      muteBuffer(menu.networkId, menu.target, opt.preset);
                      onClose();
                    }}
                  >
                    <span className="flex-1">{opt.label}</span>
                    {selected && <Check size={14} className="shrink-0 text-emerald-400" />}
                  </button>
                );
              })}
            </div>
          </div>
        )}
      </div>

      <div className="my-1 h-px bg-zinc-800" />
      <button
        type="button"
        role="menuitem"
        className={itemCls}
        onClick={() => {
          void exportChatlog(menu.networkId, menu.target);
          onClose();
        }}
      >
        <FileDown size={14} className="shrink-0 text-zinc-400" />
        <span>Export chatlog (.txt)</span>
      </button>
      <button
        type="button"
        role="menuitem"
        className={itemCls}
        onClick={() => {
          void clearChat(menu.networkId, menu.target);
          onClose();
        }}
      >
        <Eraser size={14} className="shrink-0 text-zinc-400" />
        <span>Clear chat</span>
      </button>

      {((chan && menu.joined) || (!chan && !isStatus)) && (
        <>
          <div className="my-1 h-px bg-zinc-800" />
          {chan && menu.joined ? (
            <button
              type="button"
              role="menuitem"
              className="flex w-full items-center gap-2 rounded px-2.5 py-1.5 text-left text-sm text-red-300 hover:bg-red-500/15 hover:text-red-200"
              onClick={() => {
                void sendText(menu.networkId, menu.target, `/part ${menu.target}`);
                onClose();
              }}
            >
              <LogOut size={14} className="shrink-0" />
              <span>Leave channel</span>
            </button>
          ) : (
            <button
              type="button"
              role="menuitem"
              className="flex w-full items-center gap-2 rounded px-2.5 py-1.5 text-left text-sm text-red-300 hover:bg-red-500/15 hover:text-red-200"
              onClick={() => {
                closeQuery(menu.networkId, menu.target);
                onClose();
              }}
            >
              <X size={14} className="shrink-0" />
              <span>Close conversation</span>
            </button>
          )}
        </>
      )}
    </div>
  );
}
