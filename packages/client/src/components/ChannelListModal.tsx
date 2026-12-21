import { useMemo, useState } from "react";
import { Hash, Loader2, RefreshCw, Search, Users } from "lucide-react";
import { closeChannelList, openBuffer, requestFocus, sendText, STATUS, useStore } from "../lib/store";
import { Formatted } from "./Formatted";
import { Badge, Btn, Check, inputCls, Modal } from "./ui";

export function ChannelListModal() {
  const list = useStore((s) => s.channelList);
  const networks = useStore((s) => s.networks);
  const netStates = useStore((s) => s.netStates);
  const [filter, setFilter] = useState("");
  const [minUsers, setMinUsers] = useState("1");
  const [hideJoined, setHideJoined] = useState(true);
  const [wrapTopics, setWrapTopics] = useState(false);

  const net = list ? networks.find((n) => n.id === list.networkId) : undefined;
  const joinedSet = useMemo(() => {
    const bufs = list ? (netStates[list.networkId]?.buffers ?? []) : [];
    return new Set(bufs.filter((b) => b.joined).map((b) => b.target.toLowerCase()));
  }, [list, netStates]);

  const filtered = useMemo(() => {
    if (!list) return [];
    const q = filter.trim().toLowerCase();
    const min = Math.max(0, Number(minUsers) || 0);
    return list.channels.filter(
      (c) =>
        /^[#&+!]/.test(c.channel) &&
        c.users >= min &&
        (!hideJoined || !joinedSet.has(c.channel.toLowerCase())) &&
        (!q || c.channel.toLowerCase().includes(q) || c.topic.toLowerCase().includes(q)),
    );
  }, [list, filter, minUsers, hideJoined, joinedSet]);

  if (!list) return null;

  const directTarget = (() => {
    const cleaned = filter.trim().replace(/^\/join\s+/i, "").trim();
    if (!cleaned) return null;
    const parts = cleaned.split(/\s+/);
    if (parts.length > 2) return null;
    const [rawName, key] = parts;
    if (!rawName || rawName === "#" || rawName === "*" || /[,:\x00-\x1f]/.test(rawName)) return null;
    const channel = /^[#&+!]/.test(rawName) ? rawName : `#${rawName}`;
    return { channel, key };
  })();
  const directJoined = directTarget ? joinedSet.has(directTarget.channel.toLowerCase()) : false;

  const join = async (channel: string, key?: string) => {
    const existing = (netStates[list.networkId]?.buffers ?? []).find(
      (b) => b.joined && b.target.toLowerCase() === channel.toLowerCase(),
    );
    if (existing) {
      closeChannelList();
      openBuffer(list.networkId, existing.target);
      return;
    }
    requestFocus(list.networkId, channel);
    closeChannelList();
    await sendText(list.networkId, STATUS, key ? `/join ${channel} ${key}` : `/join ${channel}`);
  };

  const refresh = () => {
    void sendText(list.networkId, STATUS, "/list");
  };

  const shown = filtered.slice(0, 300);

  const onEnter = () => {
    if (directTarget && (shown.length === 0 || directTarget.key || filter.trim().startsWith("#") || filter.trim().toLowerCase().startsWith("/join "))) {
      void join(directTarget.channel, directTarget.key);
    } else if (shown.length === 1) {
      void join(shown[0].channel);
    } else if (directTarget) {
      void join(directTarget.channel, directTarget.key);
    }
  };

  return (
    <Modal
      title={`Channel list${net ? ` — ${net.name}` : ""}`}
      onClose={closeChannelList}
      extraWide
      footer={
        <>
          <span className="mr-auto text-xs text-zinc-500">
            {list.status === "loading"
              ? "Fetching channels from server…"
              : `${filtered.length} matching (${list.channels.length} total)${filtered.length > shown.length ? ` · showing top ${shown.length}` : ""}`}
          </span>
          <Btn kind="ghost" onClick={refresh} disabled={list.status === "loading"}>
            <RefreshCw size={14} className={list.status === "loading" ? "animate-spin" : ""} /> Refresh
          </Btn>
          <Btn kind="outline" onClick={closeChannelList}>
            Close
          </Btn>
        </>
      }
    >
      <div className="space-y-3">
        <div className="flex flex-wrap gap-2">
          <div className="relative min-w-[14rem] flex-1">
            <Search size={14} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-zinc-500" />
            <input
              autoFocus
              className={`${inputCls} pl-8`}
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  onEnter();
                }
              }}
              placeholder="Filter channels or type #channel [key] to join…"
            />
          </div>
          {directTarget && (
            <Btn
              kind={directJoined ? "outline" : "primary"}
              onClick={() => void join(directTarget.channel, directTarget.key)}
              title={directJoined ? `Open ${directTarget.channel}` : `Join ${directTarget.channel} directly`}
            >
              {directJoined ? `Open ${directTarget.channel}` : `Join ${directTarget.channel}`}
            </Btn>
          )}
          <label className="flex items-center gap-1.5 text-xs text-zinc-400">
            <span>Min users</span>
            <input
              type="number"
              min={0}
              className={`${inputCls} !w-20`}
              value={minUsers}
              onChange={(e) => setMinUsers(e.target.value)}
            />
          </label>
          <div className="flex items-center gap-3">
            <Check checked={hideJoined} onChange={setHideJoined} label="Hide joined" />
            <Check checked={wrapTopics} onChange={setWrapTopics} label="Wrap topics" />
          </div>
        </div>

        <div className="max-h-[55vh] overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950">
          {list.status === "loading" ? (
            <div className="flex items-center justify-center gap-2 py-12 text-sm text-zinc-400">
              <Loader2 size={18} className="animate-spin text-emerald-400" /> Loading channel list…
            </div>
          ) : shown.length === 0 ? (
            <div className="space-y-3 py-10 text-center text-sm text-zinc-500">
              <div>No matching channels in the public list.</div>
              {directTarget && (
                <div className="flex flex-col items-center gap-2">
                  <div className="text-xs text-zinc-400">
                    Hidden/private channels don&apos;t appear in <code className="text-zinc-300">/list</code> — you can still join directly:
                  </div>
                  <Btn kind="primary" onClick={() => void join(directTarget.channel, directTarget.key)}>
                    {directJoined ? `Open ${directTarget.channel}` : `Join ${directTarget.channel}`}
                  </Btn>
                </div>
              )}
            </div>
          ) : (
            <table className="w-full table-fixed border-collapse text-sm">
              <thead className="sticky top-0 bg-zinc-900/95 text-xs uppercase tracking-wide text-zinc-500">
                <tr className="border-b border-zinc-800">
                  <th className="w-20 px-3 py-2" />
                  <th className="w-56 px-3 py-2 text-left font-medium">Channel</th>
                  <th className="w-24 px-3 py-2 text-right font-medium">Users</th>
                  <th className="hidden px-3 py-2 text-left font-medium sm:table-cell">Topic</th>
                </tr>
              </thead>
              <tbody>
                {shown.map((c) => {
                  const isJoined = joinedSet.has(c.channel.toLowerCase());
                  return (
                    <tr key={c.channel} className={`border-b border-zinc-900 ${isJoined ? "opacity-60" : "hover:bg-zinc-900/60"}`}>
                      <td className={`whitespace-nowrap px-3 py-1.5 ${wrapTopics ? "align-top" : ""}`}>
                        {isJoined ? (
                          <Badge tone="emerald">Joined</Badge>
                        ) : (
                          <Btn kind="primary" className="!px-2.5 !py-1 text-xs" onClick={() => void join(c.channel)}>
                            Join
                          </Btn>
                        )}
                      </td>
                      <td className={`truncate px-3 py-1.5 font-medium text-emerald-300 ${wrapTopics ? "align-top" : ""}`} title={c.channel}>
                        <span className="inline-flex max-w-full items-center gap-1">
                          <Hash size={13} className="shrink-0 opacity-60" />
                          <span className="truncate">{c.channel.replace(/^#/, "")}</span>
                        </span>
                      </td>
                      <td className={`whitespace-nowrap px-3 py-1.5 text-right tabular-nums text-zinc-300 ${wrapTopics ? "align-top" : ""}`}>
                        <span className="inline-flex items-center gap-1">
                          <Users size={12} className="opacity-50" />
                          {c.users}
                        </span>
                      </td>
                      <td
                        className={`hidden px-3 py-1.5 text-xs text-zinc-400 sm:table-cell ${wrapTopics ? "align-top whitespace-normal break-words leading-relaxed" : "truncate"}`}
                        title={wrapTopics ? undefined : c.topic}
                      >
                        <Formatted text={c.topic} />
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
        </div>
      </div>
    </Modal>
  );
}
