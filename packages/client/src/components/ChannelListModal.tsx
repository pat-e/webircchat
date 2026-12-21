import { useEffect, useMemo, useRef, useState } from "react";
import { AlertTriangle, Ban, Clock, Hash, Loader2, RefreshCw, Search, Users } from "lucide-react";
import { closeChannelList, openBuffer, requestFocus, sendText, STATUS, useStore } from "../lib/store";
import { Formatted } from "./Formatted";
import { Badge, Btn, Check, inputCls, Modal } from "./ui";

export function ChannelListModal() {
  const list = useStore((s) => s.channelList);
  const networks = useStore((s) => s.networks);
  const netStates = useStore((s) => s.netStates);
  const alerts = useStore((s) => s.alerts);
  const [filter, setFilter] = useState("");
  const [minUsers, setMinUsers] = useState("1");
  const [hideJoined, setHideJoined] = useState(true);
  const [wrapTopics, setWrapTopics] = useState(false);
  const [autoRetryList, setAutoRetryList] = useState(true);
  const [now, setNow] = useState(() => Date.now());
  const retriedAtRef = useRef<number | null>(null);
  const [confirmBanned, setConfirmBanned] = useState<{
    channel: string;
    key?: string;
    message: string;
    updatedAt: number;
  } | null>(null);

  const net = list ? networks.find((n) => n.id === list.networkId) : undefined;
  const joinedSet = useMemo(() => {
    const bufs = list ? (netStates[list.networkId]?.buffers ?? []) : [];
    return new Set(bufs.filter((b) => b.joined).map((b) => b.target.toLowerCase()));
  }, [list, netStates]);

  const bannedMap = useMemo(() => {
    const map = new Map<string, { message: string; updatedAt: number }>();
    if (!list) return map;
    for (const a of alerts) {
      if (
        a.networkId === list.networkId &&
        a.category === "channel" &&
        a.target &&
        a.status !== "resolved" &&
        /\(\+b\)|\bbanned\b|cannot join channel.*\+b/i.test(a.message)
      ) {
        const key = a.target.toLowerCase();
        if (!joinedSet.has(key) && !map.has(key)) {
          map.set(key, { message: a.message, updatedAt: a.updatedAt });
        }
      }
    }
    return map;
  }, [list, alerts, joinedSet]);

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

  const retrySec =
    list?.status === "cooldown" && list.retryAt
      ? Math.max(0, Math.ceil((list.retryAt - now) / 1000))
      : 0;

  useEffect(() => {
    if (list?.status !== "cooldown" || !list.retryAt) return;
    setAutoRetryList(true);
    setNow(Date.now());
    const t = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(t);
  }, [list?.status, list?.retryAt, list?.networkId]);

  useEffect(() => {
    if (list?.status !== "cooldown" || !list.retryAt || !autoRetryList || retrySec > 0) return;
    if (retriedAtRef.current === list.retryAt) return;
    retriedAtRef.current = list.retryAt;
    void sendText(list.networkId, STATUS, "/list");
  }, [list?.status, list?.retryAt, list?.networkId, autoRetryList, retrySec]);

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
  const directBan = directTarget && !directJoined ? bannedMap.get(directTarget.channel.toLowerCase()) : undefined;

  const doJoin = async (channel: string, key?: string) => {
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

  const join = async (channel: string, key?: string) => {
    const k = channel.toLowerCase();
    if (!joinedSet.has(k)) {
      const ban = bannedMap.get(k);
      if (ban) {
        setConfirmBanned({ channel, key, ...ban });
        return;
      }
    }
    await doJoin(channel, key);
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
    <>
    <Modal
      title={`Channel list${net ? ` — ${net.name}` : ""}`}
      onClose={closeChannelList}
      dismissable={!confirmBanned}
      extraWide
      footer={
        <>
          <span className="mr-auto text-xs text-zinc-500">
            {list.status === "loading"
              ? "Fetching channels from server…"
              : list.status === "cooldown"
                ? retrySec > 0
                  ? `Server cooldown · ${autoRetryList ? `retrying in ${retrySec}s` : `ready in ${retrySec}s`}`
                  : "Ready to retry /list"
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
              kind={directJoined ? "outline" : directBan ? "outline" : "primary"}
              className={directBan ? "!border-red-500/40 !text-red-300 hover:!bg-red-950/50" : undefined}
              onClick={() => void join(directTarget.channel, directTarget.key)}
              title={
                directJoined
                  ? `Open ${directTarget.channel}`
                  : directBan
                    ? `${directBan.message} — click to confirm before trying to join again`
                    : `Join ${directTarget.channel} directly`
              }
            >
              {directBan && <Ban size={13} />}
              {directJoined
                ? `Open ${directTarget.channel}`
                : directBan
                  ? `Join ${directTarget.channel} (Banned)`
                  : `Join ${directTarget.channel}`}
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
          ) : list.status === "cooldown" ? (
            <div className="flex flex-col items-center justify-center gap-3 px-6 py-12 text-center">
              <div className="flex items-center gap-2 text-sm font-medium text-amber-200">
                <Clock size={18} className="text-amber-400" />
                <span>Server warmup cooldown</span>
              </div>
              {list.message && <p className="max-w-md text-xs text-zinc-400">{list.message}</p>}
              <div className="text-sm text-zinc-200">
                {retrySec > 0 ? (
                  autoRetryList ? (
                    <>Automatically retrying <code className="text-emerald-300">/list</code> in <strong className="tabular-nums text-amber-300">{retrySec}s</strong>…</>
                  ) : (
                    <>Ready to retry in <strong className="tabular-nums text-amber-300">{retrySec}s</strong></>
                  )
                ) : (
                  "Ready to fetch channel list."
                )}
              </div>
              <div className="flex flex-wrap items-center justify-center gap-3 pt-1">
                <label className="flex cursor-pointer items-center gap-1.5 text-xs text-zinc-300">
                  <input
                    type="checkbox"
                    className="accent-emerald-500"
                    checked={autoRetryList}
                    onChange={(e) => setAutoRetryList(e.target.checked)}
                  />
                  Auto-retry when ready
                </label>
                <Btn kind="outline" className="!px-2.5 !py-1 text-xs" onClick={refresh}>
                  <RefreshCw size={12} /> Retry now
                </Btn>
              </div>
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
                  const ban = !isJoined ? bannedMap.get(c.channel.toLowerCase()) : undefined;
                  return (
                    <tr
                      key={c.channel}
                      className={`border-b border-zinc-900 ${
                        isJoined
                          ? "opacity-60"
                          : ban
                            ? "bg-red-950/20 hover:bg-red-950/30"
                            : "hover:bg-zinc-900/60"
                      }`}
                    >
                      <td className={`whitespace-nowrap px-3 py-1.5 ${wrapTopics ? "align-top" : ""}`}>
                        {isJoined ? (
                          <Badge tone="emerald">Joined</Badge>
                        ) : ban ? (
                          <Btn
                            kind="outline"
                            className="!border-red-500/40 !px-2.5 !py-1 text-xs !text-red-300 hover:!bg-red-950/50"
                            title={`${ban.message} — click to confirm before retrying`}
                            onClick={() => void join(c.channel)}
                          >
                            Join
                          </Btn>
                        ) : (
                          <Btn kind="primary" className="!px-2.5 !py-1 text-xs" onClick={() => void join(c.channel)}>
                            Join
                          </Btn>
                        )}
                      </td>
                      <td className={`truncate px-3 py-1.5 font-medium ${ban ? "text-red-200" : "text-emerald-300"} ${wrapTopics ? "align-top" : ""}`} title={c.channel}>
                        <span className="inline-flex max-w-full items-center gap-1.5">
                          <Hash size={13} className="shrink-0 opacity-60" />
                          <span className="truncate">{c.channel.replace(/^#/, "")}</span>
                          {ban && (
                            <span title={`${ban.message} (${new Date(ban.updatedAt).toLocaleString()})`}>
                              <Badge tone="red" className="shrink-0">
                                <Ban size={10} /> Banned
                              </Badge>
                            </span>
                          )}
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
    {confirmBanned && (
      <Modal
        title={`Join banned channel ${confirmBanned.channel}?`}
        onClose={() => setConfirmBanned(null)}
        footer={
          <>
            <Btn kind="outline" autoFocus onClick={() => setConfirmBanned(null)}>
              Cancel
            </Btn>
            <Btn
              kind="danger"
              onClick={() => {
                const target = confirmBanned;
                setConfirmBanned(null);
                void doJoin(target.channel, target.key);
              }}
            >
              Try joining anyway
            </Btn>
          </>
        }
      >
        <div className="space-y-3 text-sm text-zinc-300">
          <div className="flex items-start gap-2.5 rounded-lg border border-red-500/30 bg-red-500/10 p-3 text-xs text-red-200">
            <AlertTriangle size={16} className="mt-0.5 shrink-0 text-red-400" />
            <div className="space-y-1">
              <div className="font-medium text-red-100">{confirmBanned.message}</div>
              <div className="text-red-300/80">Last seen {new Date(confirmBanned.updatedAt).toLocaleString()}</div>
            </div>
          </div>
          <p className="text-zinc-400">
            Repeatedly trying to join a channel you&apos;re banned from can trigger a server flood/ban. Only continue if you believe the ban has expired or been lifted.
          </p>
        </div>
      </Modal>
    )}
    </>
  );
}
