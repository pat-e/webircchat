import { useEffect, useMemo, useState } from "react";
import {
  AlertCircle,
  Ban,
  CheckCircle2,
  ClipboardPaste,
  Download,
  DownloadCloud,
  Inbox,
  Loader2,
  Lock,
  Pause,
  Play,
  RotateCcw,
  Trash2,
  X,
} from "lucide-react";
import type { PendingDccOffer, Transfer } from "@webircchat/shared";
import { api, type ParsedPaste } from "../lib/api";
import { dayKey, formatBytes, formatDateTime, formatEta, formatSpeed, formatTime } from "../lib/format";
import { confirmDownloads, errText, guard, toast, useStore } from "../lib/store";
import { ACTIVE_STATUSES } from "./Sidebar";
import { Badge, Btn, Card, cx, Empty, Field, inputCls, PageHeader, ProgressBar } from "./ui";

const statusMeta: Record<Transfer["status"], { label: string; tone: "emerald" | "amber" | "sky" | "zinc" | "red" | "indigo" }> = {
  downloading: { label: "Downloading", tone: "emerald" },
  extracting: { label: "Extracting", tone: "indigo" },
  waiting_bot: { label: "Waiting for bot", tone: "amber" },
  requesting: { label: "Requesting", tone: "sky" },
  queued: { label: "Queued", tone: "zinc" },
  paused: { label: "Paused", tone: "amber" },
  completed: { label: "Completed", tone: "emerald" },
  failed: { label: "Failed", tone: "red" },
  cancelled: { label: "Cancelled", tone: "zinc" },
};
const isActive = (t: Transfer) => (ACTIVE_STATUSES as readonly string[]).includes(t.status);
const order: Record<string, number> = { extracting: 0, downloading: 1, waiting_bot: 2, requesting: 3, queued: 4, paused: 5 };

export function DownloadsView() {
  const transfers = useStore((s) => s.transfers);
  const offers = useStore((s) => s.offers);
  const active = useMemo(() => transfers.filter(isActive).sort((a, b) => order[a.status] - order[b.status] || a.createdAt - b.createdAt), [transfers]);
  const speed = active.reduce((n, t) => n + (t.status === "downloading" ? t.speedBps : 0), 0);
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHeader
        title="Downloads"
        icon={<DownloadCloud size={18} />}
        subtitle={active.length ? `${active.length} pending · ${formatSpeed(speed)}` : "XDCC download manager"}
      />
      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-3 sm:p-5">
        <SmartPaste />
        {offers.length > 0 && <Offers offers={offers} />}
        <ActiveList active={active} />
        <History transfers={transfers} />
      </div>
    </div>
  );
}

// ------------------------------------------------------------ smart paste
function ranges(nums: number[]): string {
  const s = [...new Set(nums)].sort((a, b) => a - b);
  const out: string[] = [];
  for (let i = 0; i < s.length; ) {
    let j = i;
    while (j + 1 < s.length && s[j + 1] === s[j] + 1) j++;
    out.push(j > i ? `#${s[i]}–${s[j]}` : `#${s[i]}`);
    i = j + 1;
  }
  return out.join(", ");
}

function SmartPaste() {
  const networks = useStore((s) => s.networks);
  const [text, setText] = useState("");
  const [bot, setBot] = useState("");
  const [networkId, setNetworkId] = useState("");
  const [preview, setPreview] = useState<{ text: string; bot: string; data: ParsedPaste } | null>(null);
  const parsed = preview?.text === text && preview.bot === bot ? preview.data : null;
  const [parsing, setParsing] = useState(false);
  const [busy, setBusy] = useState(false);

  const parse = async () => {
    if (!text.trim()) return setPreview(null);
    setParsing(true);
    try {
      setPreview({ text, bot, data: await api.parse(text, bot.trim() || undefined) });
    } catch (e) {
      setPreview(null);
      toast("error", errText(e));
    } finally {
      setParsing(false);
    }
  };
  useEffect(() => {
    if (!text.trim()) {
      setPreview(null);
      return;
    }
    let active = true;
    const h = setTimeout(() => {
      api.parse(text, bot.trim() || undefined).then(
        (data) => active && setPreview({ text, bot, data }),
        () => active && setPreview(null),
      );
    }, 450);
    return () => {
      active = false;
      clearTimeout(h);
    };
  }, [text, bot]);

  const byBot = useMemo(() => {
    const m = new Map<string, number[]>();
    for (const r of parsed?.requests ?? []) m.set(r.bot, [...(m.get(r.bot) ?? []), r.packNumber]);
    return [...m];
  }, [parsed]);
  const reqCount = parsed?.requests.length ?? 0;
  const needNetwork = reqCount > 0 && !parsed!.urls.length && !networkId;
  const missingBot = byBot.some(([b]) => !b);

  const submit = async () => {
    if (!parsed) return;
    setBusy(true);
    const url = parsed.urls[0];
    const target = networkId || (url && networks.find((n) => n.host.toLowerCase() === url.host.toLowerCase() && n.port === url.port && n.tls === url.tls)?.id);
    const items = parsed.requests.map(({ bot, packNumber }) => ({ networkId: target || "", bot, packNumber }));
    if (!(await confirmDownloads(items))) return setBusy(false);
    const r = await guard(api.importPaste({ text, networkId: networkId || undefined, bot: bot.trim() || undefined }));
    setBusy(false);
    if (r) {
      toast("success", r.length ? `Queued ${r.length} transfer${r.length === 1 ? "" : "s"}` : "Network added — connecting");
      setText("");
      setPreview(null);
    }
  };

  return (
    <Card title="Quick import" icon={<ClipboardPaste size={16} className="text-emerald-400" />}>
      <div className="grid gap-3 lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
        <div className="space-y-3">
          <textarea
            value={text}
            onChange={(e) => setText(e.target.value)}
            rows={5}
            spellCheck={false}
            className={cx(inputCls, "min-h-28 resize-y font-mono text-[13px]")}
            placeholder={"irc://irc.example.org/chat\n/msg ASource|Gerozaemon xdcc send #70\n/msg Bot xdcc batch #12-15"}
          />
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="Target network" hint="Used when the paste has no irc:// link">
              <select className={inputCls} value={networkId} onChange={(e) => setNetworkId(e.target.value)}>
                <option value="">Auto (from irc:// links)</option>
                {networks.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name}
                  </option>
                ))}
              </select>
            </Field>
            <Field label="Default bot" hint="Optional, for lines without a bot name">
              <input className={inputCls} value={bot} onChange={(e) => setBot(e.target.value)} placeholder="BotName" />
            </Field>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Btn kind="outline" onClick={() => void parse()} disabled={!text.trim() || parsing}>
              {parsing ? <Loader2 size={14} className="animate-spin" /> : null} Parse
            </Btn>
            <Btn kind="primary" onClick={() => void submit()} disabled={!parsed || busy || (!reqCount && !parsed.urls.length) || needNetwork || missingBot}>
              {busy ? <Loader2 size={14} className="animate-spin" /> : <Download size={14} />}
              {reqCount ? `Queue All (${reqCount})` : "Connect & join"}
            </Btn>
            {needNetwork && <span className="text-xs text-amber-400">No irc:// link found — select a target network.</span>}
            {missingBot && <span className="text-xs text-amber-400">Some packs have no bot — set a default bot.</span>}
          </div>
        </div>
        <div className="rounded-lg border border-zinc-800 bg-zinc-950/60 p-3 text-sm">
          <div className="mb-2 text-xs font-medium uppercase tracking-wide text-zinc-500">Preview</div>
          {!parsed ? (
            <p className="text-zinc-600">Paste irc:// links and xdcc commands — the preview updates as you type.</p>
          ) : !parsed.urls.length && !parsed.requests.length ? (
            <p className="flex items-center gap-2 text-amber-400">
              <AlertCircle size={14} /> Nothing recognised.
            </p>
          ) : (
            <div className="space-y-3">
              {parsed.urls.length > 0 && (
                <div>
                  <div className="mb-1 text-xs text-zinc-500">Networks &amp; channels</div>
                  <ul className="space-y-1">
                    {parsed.urls.map((u, i) => (
                      <li key={i} className="flex flex-wrap items-center gap-1.5">
                        <code className="text-zinc-200">
                          {u.host}:{u.port}
                        </code>
                        <Badge tone={u.tls ? "emerald" : "zinc"}>{u.tls ? "TLS" : "plain"}</Badge>
                        {u.channels.map((c) => (
                          <Badge key={c} tone="indigo">
                            {c}
                          </Badge>
                        ))}
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              {byBot.length > 0 && (
                <div>
                  <div className="mb-1 text-xs text-zinc-500">Packs ({reqCount})</div>
                  <ul className="space-y-1">
                    {byBot.map(([b, nums]) => (
                      <li key={b} className="flex flex-wrap items-baseline gap-2">
                        <span className={cx("font-medium", b ? "text-emerald-300" : "text-amber-400")}>{b || "(no bot)"}</span>
                        <span className="font-mono text-xs text-zinc-400">{ranges(nums)}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </Card>
  );
}

// ------------------------------------------------------------ offers
function Offers({ offers }: { offers: PendingDccOffer[] }) {
  const networks = useStore((s) => s.networks);
  return (
    <div className="rounded-xl border border-amber-500/40 bg-amber-500/10 p-3">
      <div className="mb-2 flex items-center gap-2 text-sm font-semibold text-amber-200">
        <Inbox size={16} /> Incoming DCC offers ({offers.length}) — awaiting approval
      </div>
      <ul className="space-y-2">
        {offers.map((o) => (
          <li key={o.id} className="flex flex-wrap items-center gap-3 rounded-lg bg-zinc-950/60 px-3 py-2">
            <div className="min-w-0 flex-1">
              <div className="truncate text-sm font-medium text-white" title={o.filename}>
                {o.filename}
              </div>
              <div className="text-xs text-zinc-400">
                from <b className="text-zinc-200">{o.bot}</b> on {networks.find((n) => n.id === o.networkId)?.name ?? "?"} · {formatBytes(o.totalBytes)}
              </div>
            </div>
            <Btn kind="primary" onClick={() => void guard(api.acceptOffer(o.id), "Offer accepted")}>
              <CheckCircle2 size={14} /> Accept
            </Btn>
            <Btn kind="dangerGhost" onClick={() => void guard(api.rejectOffer(o.id))}>
              <X size={14} /> Reject
            </Btn>
          </li>
        ))}
      </ul>
    </div>
  );
}

// ------------------------------------------------------------ active
function ActiveList({ active }: { active: Transfer[] }) {
  const paused = active.filter((t) => t.status === "paused").length;
  const enabled = active.filter((t) => t.autoResume).length;
  const allEnabled = enabled === active.length;
  return (
    <Card
      title={`Active & queued (${active.length})`}
      icon={<Download size={16} className="text-emerald-400" />}
      className="[&>header]:flex-wrap"
      actions={active.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          {paused > 0 && (
            <Btn kind="primary" onClick={() => void guard(api.resumeAll())}>
              <Play size={14} /> Resume all ({paused})
            </Btn>
          )}
          <Btn
            kind={allEnabled ? "indigo" : "outline"}
            onClick={() => void guard(api.setAutoResumeAll(!allEnabled))}
            title={allEnabled ? "Disable auto-resume for all" : "Enable auto-resume for all"}
          >
            Auto-resume all: {allEnabled ? "On" : enabled ? "Mixed" : "Off"}
          </Btn>
        </div>
      )}
    >
      <p className="mb-2 text-xs leading-relaxed text-zinc-400">
        Downloads pause after a restart by default to avoid heavy disk activity at boot. Enable Auto-resume for individual downloads or the whole queue to start them automatically.
      </p>
      {active.length === 0 ? (
        <Empty icon={<DownloadCloud size={36} />} title="Nothing downloading">
          Paste a link above, click “Queue” on a pack announced in chat, or use XDCC Search.
        </Empty>
      ) : (
        <ul className="-my-2 divide-y divide-zinc-800">
          {active.map((t) => (
            <ActiveRow key={t.id} t={t} />
          ))}
        </ul>
      )}
    </Card>
  );
}

function ActiveRow({ t }: { t: Transfer }) {
  const net = useStore((s) => s.networks.find((n) => n.id === t.networkId)?.name);
  const preferSsl = useStore((s) => s.settings?.preferSslDcc);
  const unencryptedFallback = !!t.plainFallback || (!!preferSsl && (t.mode === "active" || t.mode === "passive"));
  const ssl = t.mode === "active_ssl" || t.mode === "passive_ssl";
  const passive = t.mode === "passive" || t.mode === "passive_ssl";
  const meta = statusMeta[t.status];
  const pct = t.status === "extracting" ? 100 : t.totalBytes ? (t.receivedBytes / t.totalBytes) * 100 : 0;
  const dl = t.status === "downloading";
  const ext = t.status === "extracting";
  return (
    <li className="space-y-1.5 py-3">
      <div className="flex flex-wrap items-center gap-2">
        <span className="min-w-0 flex-1 basis-36 truncate text-sm font-medium text-white" title={t.filename || undefined}>
          {t.filename || (t.packNumber > 0 ? `${t.bot} #${t.packNumber}` : t.bot)}
        </span>
        <Badge tone={meta.tone}>
          {ext && <Loader2 size={11} className="animate-spin" />}
          {meta.label}
        </Badge>
        {!ext && t.mode && (
          <Badge
            tone={ssl ? "emerald" : unencryptedFallback ? "amber" : passive ? "indigo" : "zinc"}
            title={!ssl && unencryptedFallback ? "Prefer SSL DCC is enabled, but this bot used plain unencrypted DCC" : undefined}
          >
            {ssl && <Lock size={11} className="mr-1 inline-block" />}
            {passive ? "Passive" : "Active"} {ssl ? "SSL" : unencryptedFallback ? "DCC (unencrypted)" : "DCC"}
          </Badge>
        )}
        {!ext && !t.mode && t.plainFallback && (
          <Badge tone="amber" title="Bot did not accept SSL (SSEND) — using plain unencrypted DCC">
            Unencrypted DCC
          </Badge>
        )}
        {!ext && (
        <div className="flex flex-wrap items-center gap-2">
          <label className="flex cursor-pointer items-center gap-1.5 text-xs text-zinc-300" title="Auto-resume on restart">
            <input
              type="checkbox"
              className="accent-emerald-500"
              checked={t.autoResume}
              onChange={(e) => void guard(api.setAutoResume(t.id, e.target.checked))}
            />
            Auto-resume
          </label>
          {t.status === "paused" ? (
            <Btn kind="primary" className="!px-2 !py-1" onClick={() => void guard(api.resume(t.id))}>
              <Play size={14} /> Resume
            </Btn>
          ) : (
            <Btn className="!px-2 !py-1" onClick={() => void guard(api.pause(t.id))}>
              <Pause size={14} /> Pause
            </Btn>
          )}
          <Btn kind="dangerGhost" className="!px-2 !py-1" onClick={() => void guard(api.cancel(t.id))} title="Cancel">
            <Ban size={14} /> Cancel
          </Btn>
        </div>
        )}
      </div>
      <ProgressBar value={pct} active={dl || ext} tone={dl ? "emerald" : ext ? "indigo" : "amber"} />
      <div className="flex flex-wrap items-center gap-x-4 gap-y-0.5 text-xs text-zinc-400">
        <span className="tabular-nums">
          {formatBytes(t.receivedBytes)} / {formatBytes(t.totalBytes)}
          {t.totalBytes ? ` (${pct.toFixed(1)}%)` : ""}
        </span>
        {dl && <span className="tabular-nums text-emerald-300">{formatSpeed(t.speedBps)}</span>}
        {dl && <span className="tabular-nums">ETA {formatEta(t.etaSeconds)}</span>}
        {t.createdAt > 0 && (
          <span className="tabular-nums text-zinc-500">Queued {dayKey(t.createdAt)} {formatTime(t.createdAt)}</span>
        )}
        {t.updatedAt > 0 && t.updatedAt - t.createdAt >= 1000 && !dl && (
          <span className="tabular-nums text-zinc-500">Updated {dayKey(t.updatedAt)} {formatTime(t.updatedAt)}</span>
        )}
        {t.queuePosition != null && <span className="text-amber-300">Bot queue position {t.queuePosition}</span>}
        <span className="text-zinc-500">
          {t.bot} {t.packNumber > 0 ? `#${t.packNumber}` : "· direct DCC"} · {net ?? "?"}
          {t.channel ? ` ${t.channel}` : ""}
        </span>
        {t.retries > 0 && <span className="text-zinc-500">retry {t.retries}</span>}
      </div>
      {t.statusMessage && <div className="truncate text-xs text-zinc-500" title={t.statusMessage}>{t.statusMessage}</div>}
    </li>
  );
}

// ------------------------------------------------------------ history
type Filter = "all" | "completed" | "failed" | "cancelled";
function History({ transfers }: { transfers: Transfer[] }) {
  const [filter, setFilter] = useState<Filter>("all");
  const [q, setQ] = useState("");
  const done = useMemo(() => transfers.filter((t) => !isActive(t)).sort((a, b) => (b.completedAt ?? b.updatedAt) - (a.completedAt ?? a.updatedAt)), [transfers]);
  const counts = { all: done.length, completed: done.filter((t) => t.status === "completed").length, failed: done.filter((t) => t.status === "failed").length, cancelled: done.filter((t) => t.status === "cancelled").length };
  const list = done.filter((t) => (filter === "all" || t.status === filter) && (!q || `${t.filename} ${t.bot}`.toLowerCase().includes(q.toLowerCase())));

  return (
    <Card
      title="Completed & failed"
      icon={<CheckCircle2 size={16} className="text-indigo-400" />}
      actions={
        <Btn kind="ghost" className="!py-1" disabled={!counts.completed} onClick={() => void guard(api.clearTransfers(), "Cleared completed")}>
          <Trash2 size={14} /> Clear completed
        </Btn>
      }
    >
      <div className="mb-3 flex flex-wrap items-center gap-2">
        {(["all", "completed", "failed", "cancelled"] as Filter[]).map((f) => (
          <button
            key={f}
            onClick={() => setFilter(f)}
            className={cx("rounded-full border px-3 py-1 text-xs font-medium capitalize", filter === f ? "border-indigo-500 bg-indigo-500/20 text-indigo-200" : "border-zinc-700 text-zinc-400 hover:bg-zinc-800")}
          >
            {f} <span className="text-zinc-500">{counts[f]}</span>
          </button>
        ))}
        <input className={cx(inputCls, "ml-auto !w-48")} placeholder="Filter by name…" value={q} onChange={(e) => setQ(e.target.value)} />
      </div>
      {list.length === 0 ? (
        <p className="py-6 text-center text-sm text-zinc-600">{done.length ? "No transfers match." : "No finished transfers yet."}</p>
      ) : (
        <ul className="divide-y divide-zinc-800">
          {list.map((t) => (
            <HistoryRow key={t.id} t={t} />
          ))}
        </ul>
      )}
    </Card>
  );
}

function HistoryRow({ t }: { t: Transfer }) {
  const end = t.completedAt ?? t.updatedAt;
  const meta = statusMeta[t.status];
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2.5">
      <div className="min-w-0 flex-1 basis-64">
        <div className="flex items-center gap-2">
          <span className="truncate text-sm font-medium text-zinc-100" title={t.filename || undefined}>
            {t.filename || (t.packNumber > 0 ? `${t.bot} #${t.packNumber}` : t.bot)}
          </span>
          <Badge tone={meta.tone}>{meta.label}</Badge>
        </div>
        <div className="mt-0.5 flex flex-wrap gap-x-3 text-xs text-zinc-500">
          <span>{formatBytes(t.status === "completed" ? (t.totalBytes ?? t.receivedBytes) : t.totalBytes)}</span>
          <span title={`Queued ${dayKey(t.createdAt)} ${formatTime(t.createdAt)} · ${t.completedAt != null ? "Finished" : "Updated"} ${dayKey(end)} ${formatTime(end)}`}>
            {formatDateTime(end)}
          </span>
          <span>
            {t.bot} {t.packNumber > 0 ? `#${t.packNumber}` : "· direct DCC"}
          </span>
        </div>
        {t.localPath && t.status === "completed" && (
          <div className="mt-0.5 truncate font-mono text-[11px] text-zinc-600" title={t.localPath}>
            {t.localPath}
          </div>
        )}
        {t.status === "completed" && t.statusMessage && t.statusMessage !== "Completed" && (
          <div className={cx("mt-0.5 text-xs", t.statusMessage.includes("failed") ? "text-amber-400" : "text-emerald-400/80")}>
            {t.statusMessage}
          </div>
        )}
        {t.error && <div className="mt-0.5 text-xs text-red-400">{t.error}</div>}
      </div>
      <div className="flex items-center gap-1">
        {(t.packNumber > 0 || t.fileComplete) && (t.status === "failed" || t.status === "cancelled") && (
          <Btn kind="outline" className="!px-2 !py-1" onClick={() => void guard(api.retry(t.id))}>
            <RotateCcw size={14} /> Retry
          </Btn>
        )}
        <Btn kind="ghost" className="!px-2 !py-1" onClick={() => void guard(api.removeTransfer(t.id))} title="Remove from list (file stays on disk)" aria-label="Remove">
          <Trash2 size={14} />
        </Btn>
      </div>
    </li>
  );
}
