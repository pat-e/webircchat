import { useMemo, useRef, useState } from "react";
import { AlertTriangle, ArrowDown, ArrowUp, Check, Download, Loader2, Search } from "lucide-react";
import type { SearchResult } from "@webircchat/shared";
import { api } from "../lib/api";
import { formatBytes, parseSizeText } from "../lib/format";
import { errText, getState, toast } from "../lib/store";
import { Badge, Btn, cx, Empty, inputCls, PageHeader } from "./ui";

type Source = "all" | "nibl" | "sunxdcc" | "local";
const SOURCES: { id: Source; label: string }[] = [
  { id: "all", label: "All" },
  { id: "nibl", label: "NIBL" },
  { id: "sunxdcc", label: "SunXDCC" },
  { id: "local", label: "Joined Channels" },
];
const sourceTone = { nibl: "indigo", sunxdcc: "amber", local: "emerald" } as const;
const sourceLabel = { nibl: "NIBL", sunxdcc: "SunXDCC", local: "Joined" } as const;

type SortKey = "filename" | "size" | "bot" | "packNumber";
const keyOf = (r: SearchResult) => `${r.source}|${r.host}|${r.channel}|${r.bot}|${r.packNumber}`;
const sizeOf = (r: SearchResult) => r.sizeBytes ?? parseSizeText(r.size);

export function SearchView() {
  const [q, setQ] = useState("");
  const [source, setSource] = useState<Source>("all");
  const [loading, setLoading] = useState(false);
  const [results, setResults] = useState<SearchResult[] | null>(null);
  const [warnings, setWarnings] = useState<string[]>([]);
  const [error, setError] = useState("");
  const [sort, setSort] = useState<{ key: SortKey; dir: 1 | -1 } | null>(null);
  const [queued, setQueued] = useState<Record<string, true>>({});
  const [busy, setBusy] = useState<string | null>(null);
  const abort = useRef<AbortController | null>(null);

  const run = async (src = source) => {
    const term = q.trim();
    if (!term) return;
    abort.current?.abort();
    const ac = (abort.current = new AbortController());
    setLoading(true);
    setError("");
    try {
      const r = await api.search(term, src, ac.signal);
      setResults(r.results);
      setWarnings(r.warnings);
    } catch (e) {
      if (ac.signal.aborted) return;
      setResults(null);
      setError(errText(e));
    } finally {
      if (abort.current === ac) setLoading(false);
    }
  };

  const sorted = useMemo(() => {
    if (!results || !sort) return results;
    const { key, dir } = sort;
    return results.slice().sort((a, b) => {
      const v = key === "size" ? sizeOf(a) - sizeOf(b) : key === "packNumber" ? a.packNumber - b.packNumber : String(a[key] ?? "").localeCompare(String(b[key] ?? ""), undefined, { sensitivity: "base", numeric: true });
      return v * dir;
    });
  }, [results, sort]);

  const toggleSort = (key: SortKey) => setSort((s) => (s?.key === key ? (s.dir === 1 ? { key, dir: -1 } : null) : { key, dir: 1 }));

  const queue = async (r: SearchResult) => {
    const k = keyOf(r);
    setBusy(k);
    try {
      const nets = getState().networks;
      const net = (r.networkId && nets.find((n) => n.id === r.networkId)) || nets.find((n) => n.host.toLowerCase() === r.host.toLowerCase());
      const cmd = `xdcc send #${r.packNumber}`;
      // The import endpoint connects / joins automatically. Reuse a saved network
      // for the same host; otherwise let the server create one from an ircs:// URL.
      const out = net
        ? await api.importPaste({ text: cmd, networkId: net.id, channel: r.channel || undefined, bot: r.bot })
        : await api.importPaste({ text: `${r.channel ? `ircs://${r.host}/${encodeURIComponent(r.channel)}` : `ircs://${r.host}`}\n${cmd}`, bot: r.bot });
      setQueued((m) => ({ ...m, [k]: true }));
      toast("success", out.length ? `Queued ${r.bot} #${r.packNumber}${net ? "" : ` — added network ${r.host}`}` : "Request sent");
    } catch (e) {
      toast("error", errText(e));
    } finally {
      setBusy(null);
    }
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
      <PageHeader title="XDCC Search" icon={<Search size={18} />} subtitle="Search NIBL, SunXDCC and packs seen in your joined channels" />
      <div className="border-b border-zinc-800 bg-zinc-950 p-3 sm:px-5">
        <form
          className="flex gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            void run();
          }}
        >
          <div className="relative flex-1">
            <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-zinc-500" />
            <input autoFocus value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search packs, e.g. “ubuntu 24.04 iso”" className={cx(inputCls, "!py-2 pl-9")} />
          </div>
          <Btn kind="primary" type="submit" disabled={loading || !q.trim()}>
            {loading ? <Loader2 size={14} className="animate-spin" /> : <Search size={14} />} Search
          </Btn>
        </form>
        <div className="mt-2 flex flex-wrap gap-1.5">
          {SOURCES.map((s) => (
            <button
              key={s.id}
              onClick={() => {
                setSource(s.id);
                if (q.trim() && results) void run(s.id);
              }}
              className={cx("rounded-full border px-3 py-1 text-xs font-medium", source === s.id ? "border-indigo-500 bg-indigo-500/20 text-indigo-200" : "border-zinc-700 text-zinc-400 hover:bg-zinc-800")}
            >
              {s.label}
            </button>
          ))}
        </div>
      </div>

      <div className="min-h-0 flex-1 overflow-auto">
        {warnings.length > 0 && (
          <div className="m-3 space-y-1 rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-sm text-amber-200 sm:mx-5">
            {warnings.map((w, i) => (
              <div key={i} className="flex items-start gap-2">
                <AlertTriangle size={14} className="mt-0.5 shrink-0" /> <span className="break-all">{w}</span>
              </div>
            ))}
          </div>
        )}
        {error && <div className="m-3 rounded-lg border border-red-500/30 bg-red-500/10 p-3 text-sm text-red-300 sm:mx-5">{error}</div>}
        {loading && !results && <Empty icon={<Loader2 size={32} className="animate-spin" />} title="Searching…" />}
        {!loading && !results && !error && <Empty icon={<Search size={36} />} title="Find packs">Type a name above. Queueing a result connects to its network and joins its channel automatically.</Empty>}
        {sorted && sorted.length === 0 && !loading && <Empty icon={<Search size={36} />} title="No results">Try different keywords or another source.</Empty>}
        {sorted && sorted.length > 0 && (
          <table className="w-full min-w-[40rem] border-collapse text-sm">
            <thead className="sticky top-0 z-10 bg-zinc-950 text-xs uppercase tracking-wide text-zinc-500">
              <tr className="border-b border-zinc-800">
                <SortHead k="filename" className="sm:pl-5">Filename</SortHead>
                <SortHead k="size">Size</SortHead>
                <SortHead k="bot">Bot</SortHead>
                <SortHead k="packNumber">Pack</SortHead>
                <th className="hidden px-3 py-2 text-left font-medium md:table-cell">Network / Channel</th>
                <th className="px-3 py-2 text-left font-medium">Source</th>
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
                    <td className="px-3 py-2">
                      <Badge tone={sourceTone[r.source]}>{sourceLabel[r.source]}</Badge>
                    </td>
                    <td className="px-3 py-2 text-right sm:pr-5">
                      <Btn kind={queued[k] ? "outline" : "primary"} className="!px-2.5 !py-1" disabled={busy === k} onClick={() => void queue(r)}>
                        {busy === k ? <Loader2 size={14} className="animate-spin" /> : queued[k] ? <Check size={14} /> : <Download size={14} />}
                        {queued[k] ? "Queued" : "Queue"}
                      </Btn>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
      {sorted && sorted.length > 0 && <div className="border-t border-zinc-800 bg-zinc-950 px-5 py-1.5 text-xs text-zinc-500">{sorted.length} result{sorted.length === 1 ? "" : "s"}</div>}
    </div>
  );
}
