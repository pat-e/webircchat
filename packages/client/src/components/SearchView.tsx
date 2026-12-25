import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ArrowDown, ArrowUp, Check, Download, Loader2, MessageSquare, RefreshCw, RotateCcw, Search, X } from "lucide-react";
import { findChannelRequestRule, type NetworkChannel, type SearchResult } from "@webircchat/shared";
import { api } from "../lib/api";
import { formatBytes, parseSizeText } from "../lib/format";
import { confirmDownloads, errText, getState, openChannelRequestHelper, refreshRequestRules, toast, useStore } from "../lib/store";
import { Btn, cx, Empty, inputCls, PageHeader } from "./ui";

type SortKey = "filename" | "size" | "bot" | "packNumber";
const keyOf = (r: SearchResult) => `${r.host}|${r.channel}|${r.bot}|${r.packNumber}`;
// Neither network ids nor channel names contain spaces.
const channelKey = (c: NetworkChannel) => `${c.networkId} ${c.channel}`;
const parseChannel = (key: string): NetworkChannel => {
  const [networkId = "", channel = ""] = key.split(" ");
  return { networkId, channel };
};
const sizeOf = (r: SearchResult) => r.sizeBytes ?? parseSizeText(r.size);

export function SearchView() {
  const requestRules = useStore((s) => s.requestRules);
  const view = useStore((s) => s.view);
  const networks = useStore((s) => s.networks);
  const [q, setQ] = useState("");
  const [botFilter, setBotFilter] = useState("");
  const [chanFilter, setChanFilter] = useState("");
  const [loading, setLoading] = useState(false);
  const [results, setResults] = useState<SearchResult[] | null>(null);
  const [totalIndexed, setTotalIndexed] = useState<number | null>(null);
  const [serverChannels, setServerChannels] = useState<NetworkChannel[] | null>(null);
  const [serverBots, setServerBots] = useState<string[] | null>(null);
  const [error, setError] = useState("");
  const [sort, setSort] = useState<{ key: SortKey; dir: 1 | -1 } | null>(null);
  const [queued, setQueued] = useState<Record<string, true>>({});
  const [busy, setBusy] = useState<string | null>(null);
  const abort = useRef<AbortController | null>(null);

  const run = useCallback(async (term: string, channel: string, bot: string) => {
    abort.current?.abort();
    const ac = (abort.current = new AbortController());
    void refreshRequestRules(ac.signal);
    setLoading(true);
    setError("");
    try {
      const r = await api.search(term.trim(), "local", ac.signal, { ...parseChannel(channel), bot });
      setResults(Array.isArray(r?.results) ? r.results : []);
      setServerChannels(Array.isArray(r?.networkChannels) ? r.networkChannels : null);
      setServerBots(Array.isArray(r?.bots) ? r.bots : null);
      setTotalIndexed(typeof r?.totalIndexed === "number" ? r.totalIndexed : null);
    } catch (e) {
      if (ac.signal.aborted) return;
      setResults(null);
      setError(errText(e));
    } finally {
      if (abort.current === ac) setLoading(false);
    }
  }, []);

  // Auto-load captured packs whenever the user opens the Search / Pack Browser tab.
  useEffect(() => {
    if (view !== "search") return;
    void run(q, chanFilter, botFilter);
    // The server stops reading the disk for a search that nobody waits for.
    return () => abort.current?.abort();
  }, [view]); // eslint-disable-line react-hooks/exhaustive-deps

  const bots = useMemo(() => serverBots ?? [...new Set((results ?? []).map((r) => r.bot).filter(Boolean))].sort((a, b) => a.localeCompare(b, undefined, { sensitivity: "base" })), [results, serverBots]);
  const channels = useMemo(() => {
    const keys = new Set((serverChannels ?? (results ?? []).filter((r) => r.channel).map((r) => ({ networkId: r.networkId ?? "", channel: r.channel }))).map(channelKey));
    // Keep the selection visible if its channel no longer has live packs.
    if (chanFilter) keys.add(chanFilter);
    return [...keys]
      .map((key) => {
        const { networkId, channel } = parseChannel(key);
        const net = networks.find((n) => n.id === networkId);
        return { key, label: net ? `${channel} (${net.name || net.host})` : channel };
      })
      .sort((a, b) => a.label.localeCompare(b.label, undefined, { sensitivity: "base" }));
  }, [results, serverChannels, chanFilter, networks]);

  const filtered = useMemo(() => {
    if (!results) return null;
    return results.filter((r) => (!botFilter || r.bot === botFilter) && (!chanFilter || channelKey({ networkId: r.networkId ?? "", channel: r.channel }) === chanFilter));
  }, [results, botFilter, chanFilter]);

  const sorted = useMemo(() => {
    if (!filtered || !sort) return filtered;
    const { key, dir } = sort;
    return filtered.slice().sort((a, b) => {
      const v = key === "size" ? sizeOf(a) - sizeOf(b) : key === "packNumber" ? a.packNumber - b.packNumber : String(a[key] ?? "").localeCompare(String(b[key] ?? ""), undefined, { sensitivity: "base", numeric: true });
      return v * dir;
    });
  }, [filtered, sort]);

  const toggleSort = (key: SortKey) => setSort((s) => (s?.key === key ? (s.dir === 1 ? { key, dir: -1 } : null) : { key, dir: 1 }));

  const queue = async (r: SearchResult) => {
    const k = keyOf(r);
    setBusy(k);
    try {
      const nets = getState().networks;
      const net = (r.networkId && nets.find((n) => n.id === r.networkId)) || nets.find((n) => n.host.toLowerCase() === r.host.toLowerCase());
      if (!(await confirmDownloads([{ networkId: net?.id ?? "", bot: r.bot, packNumber: r.packNumber, filename: r.filename || undefined }]))) return;
      const cmd = `xdcc send #${r.packNumber}`;
      const out = net
        ? await api.importPaste({ text: cmd, networkId: net.id, channel: r.channel || undefined, bot: r.bot, filename: r.filename || undefined })
        : await api.importPaste({ text: `${r.channel ? `ircs://${r.host}/${encodeURIComponent(r.channel)}` : `ircs://${r.host}`}\n${cmd}`, bot: r.bot, filename: r.filename || undefined });
      setQueued((m) => ({ ...m, [k]: true }));
      toast("success", out.length ? `Queued ${r.filename || `${r.bot} #${r.packNumber}`}${net ? "" : ` — added network ${r.host}`}` : "Request sent");
    } catch (e) {
      toast("error", errText(e));
    } finally {
      setBusy(null);
    }
  };

  const reset = () => {
    setQ("");
    setChanFilter("");
    setBotFilter("");
    setSort(null);
    void run("", "", "");
  };

  const clearBot = () => {
    setBotFilter("");
    void run(q, chanFilter, "");
  };

  const SortHead = ({ k, children, className }: { k: SortKey; children: React.ReactNode; className?: string }) => (
    <th className={cx("px-3 py-2 text-left font-medium", className)}>
      <button onClick={() => toggleSort(k)} className="inline-flex items-center gap-1 hover:text-white">
        {children}
        {sort?.key === k && (sort.dir === 1 ? <ArrowUp size={12} /> : <ArrowDown size={12} />)}
      </button>
    </th>
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHeader
        title="Pack Browser & Search"
        icon={<Search size={18} />}
        subtitle="Browse and search XDCC packs announced in your joined channels"
        actions={
          <>
            <Btn kind="outline" onClick={reset} disabled={!q && !chanFilter && !botFilter && !sort} title="Clear the search text, channel, bot and sorting">
              <RotateCcw size={14} /> <span>Reset<span className="hidden sm:inline"> search</span></span>
            </Btn>
            <Btn kind="outline" onClick={() => void run(q, chanFilter, botFilter)} disabled={loading}>
              <RefreshCw size={14} className={loading ? "animate-spin" : ""} /> Refresh
            </Btn>
          </>
        }
      />
      <div className="border-b border-zinc-800 bg-zinc-950 p-3 sm:px-5">
        <form
          className="flex flex-wrap gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            void run(q, chanFilter, botFilter);
          }}
        >
          <div className="relative min-w-[14rem] flex-1">
            <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-zinc-500" />
            <input
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder="Search filename, bot or channel (any order, !word excludes)…"
              title="Finds packs that contain all words in any order. Put ! before a word to exclude it, such as: show 1080p !720p !-GROUP"
              className={cx(inputCls, "!py-2 pl-9 pr-8")}
            />
            {q && (
              <button
                type="button"
                onClick={() => {
                  setQ("");
                  void run("", chanFilter, botFilter);
                }}
                className="absolute right-2.5 top-1/2 -translate-y-1/2 text-zinc-500 hover:text-zinc-200"
                aria-label="Clear search"
              >
                <X size={14} />
              </button>
            )}
          </div>
          {(channels.length > 1 || !!chanFilter || !!botFilter) && (
            <select className={cx(inputCls, "!w-auto max-w-full !py-2")} value={chanFilter} onChange={(e) => {
              const next = e.target.value;
              setChanFilter(next);
              void run(q, next, botFilter);
            }} aria-label="Filter by channel">
              <option value="">{botFilter ? `All channels of ${botFilter} (${channels.length})` : "All channels"}</option>
              {channels.map((c) => (
                <option key={c.key} value={c.key}>{c.label}</option>
              ))}
            </select>
          )}
          {(bots.length > 0 || !!botFilter) && (
            <div className="flex max-w-full items-center gap-1">
              <select className={cx(inputCls, "!w-auto min-w-0 !py-2")} value={botFilter} onChange={(e) => {
                const next = e.target.value;
                setBotFilter(next);
                void run(q, chanFilter, next);
              }} aria-label="Filter by bot">
                <option value="">All bots ({bots.length})</option>
                {(botFilter && !bots.includes(botFilter) ? [botFilter, ...bots] : bots).map((b) => (
                  <option key={b} value={b}>{b}</option>
                ))}
              </select>
              {botFilter && (
                <button type="button" onClick={clearBot} className="rounded p-1.5 text-zinc-400 hover:bg-zinc-800 hover:text-white" title="Show all bots" aria-label="Clear bot selection">
                  <X size={16} />
                </button>
              )}
            </div>
          )}
          <Btn kind="primary" type="submit" disabled={loading}>
            {loading ? <Loader2 size={14} className="animate-spin" /> : <Search size={14} />} Search
          </Btn>
        </form>
      </div>

      <div className="min-h-0 flex-1 overflow-auto">
        {error && <div className="m-3 rounded-lg border border-red-500/30 bg-red-500/10 p-3 text-sm text-red-300 sm:mx-5">{error}</div>}
        {loading && !results && <Empty icon={<Loader2 size={32} className="animate-spin" />} title="Loading packs…" />}
        {sorted && sorted.length === 0 && !loading && (
          <Empty icon={<Search size={36} />} title="Find packs">
            {q.trim() || botFilter || chanFilter
              ? "No matching packs found. Clear the filter to browse all captured packs."
              : "No packs have been announced in your joined channels yet. As bots announce packs in IRC, they will appear here automatically."}
          </Empty>
        )}
        {sorted && sorted.length > 0 && (
          <table className="w-full min-w-[40rem] border-collapse text-sm">
            <thead className="sticky top-0 z-10 bg-zinc-950 text-xs uppercase tracking-wide text-zinc-500">
              <tr className="border-b border-zinc-800">
                <SortHead k="filename" className="sm:pl-5">Filename</SortHead>
                <SortHead k="size">Size</SortHead>
                <SortHead k="bot">Bot</SortHead>
                <SortHead k="packNumber">Pack</SortHead>
                <th className="hidden px-3 py-2 text-left font-medium md:table-cell">Network / Channel</th>
                <th className="px-3 py-2 sm:pr-5" />
              </tr>
            </thead>
            <tbody>
              {sorted.map((r) => {
                const k = keyOf(r);
                return (
                  <tr key={k} className="border-b border-zinc-900 hover:bg-zinc-900/60">
                    <td className="max-w-[28rem] px-3 py-2 sm:pl-5">
                      <div className="break-words font-medium text-zinc-100 [overflow-wrap:anywhere]" title={r.filename}>
                        {r.filename || "(unknown)"}
                      </div>
                    </td>
                    <td className="whitespace-nowrap px-3 py-2 tabular-nums text-zinc-300">{r.size || formatBytes(r.sizeBytes ?? null)}</td>
                    <td className="px-3 py-2 text-emerald-300">{r.bot}</td>
                    <td className="px-3 py-2 font-mono tabular-nums text-zinc-300">#{r.packNumber}</td>
                    <td className="hidden px-3 py-2 text-zinc-400 md:table-cell">
                      <div className="truncate">{r.host}</div>
                      <div className="truncate text-xs text-zinc-500">{r.channel}</div>
                    </td>
                    <td className="px-3 py-2 text-right sm:pr-5">
                      {(() => {
                        const rule = findChannelRequestRule(r.host, r.channel, requestRules);
                        if (rule && !queued[k]) {
                          return (
                            <Btn
                              kind="indigo"
                              className="!px-2.5 !py-1"
                              title={`Manual request in ${rule.requestChannel} (${rule.commandPrefix})`}
                              onClick={() =>
                                openChannelRequestHelper({
                                  rule,
                                  networkId: r.networkId,
                                  host: r.host,
                                  channel: r.channel,
                                  bot: r.bot,
                                  packNumber: r.packNumber,
                                  filename: r.filename,
                                  fallbackQueue: () => queue(r),
                                })
                              }
                            >
                              <MessageSquare size={14} /> {rule.commandPrefix} Helper
                            </Btn>
                          );
                        }
                        return (
                          <Btn kind={queued[k] ? "outline" : "primary"} className="!px-2.5 !py-1" disabled={busy === k} onClick={() => void queue(r)}>
                            {busy === k ? <Loader2 size={14} className="animate-spin" /> : queued[k] ? <Check size={14} /> : <Download size={14} />}
                            {queued[k] ? "Queued" : "Queue"}
                          </Btn>
                        );
                      })()}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
      {sorted && sorted.length > 0 && (
        <div className="border-t border-zinc-800 bg-zinc-950 px-5 py-1.5 text-xs text-zinc-500">
          {sorted.length} pack{sorted.length === 1 ? "" : "s"}
          {results && sorted.length !== results.length ? ` (filtered from ${results.length})` : ""}
          {totalIndexed !== null && totalIndexed > (results?.length ?? 0) ? ` · ${totalIndexed.toLocaleString()} total indexed` : ""}
        </div>
      )}
    </div>
  );
}
