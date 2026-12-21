import { useMemo } from "react";
import { DownloadCloud } from "lucide-react";
import { formatEta, formatSpeed } from "../lib/format";
import { setView, useStore } from "../lib/store";
import { ProgressBar } from "./ui";

export function TransferBar() {
  const transfers = useStore((s) => s.transfers);
  const info = useMemo(() => {
    const live = transfers.filter((t) => ["downloading", "extracting", "requesting", "waiting_bot", "queued"].includes(t.status));
    if (!live.some((t) => t.status !== "queued")) return null;
    const dl = live.filter((t) => t.status === "downloading");
    const main = dl.sort((a, b) => b.speedBps - a.speedBps)[0] ?? live.find((t) => t.status !== "queued")!;
    return {
      main,
      active: live.filter((t) => t.status !== "queued").length,
      queued: live.filter((t) => t.status === "queued").length,
      speed: dl.reduce((n, t) => n + t.speedBps, 0),
    };
  }, [transfers]);
  if (!info) return null;
  const { main, active, queued, speed } = info;
  const pct = main.status === "extracting" ? 100 : main.totalBytes ? (main.receivedBytes / main.totalBytes) * 100 : 0;
  return (
    <button onClick={() => setView("downloads")} className="flex w-full items-center gap-3 border-t border-zinc-800 bg-zinc-900 px-3 py-2 text-left hover:bg-zinc-800/80" title="Open Downloads">
      <DownloadCloud size={18} className="shrink-0 text-emerald-400" />
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2 text-xs">
          <span className="min-w-0 flex-1 truncate font-medium text-zinc-100">{main.filename || (main.packNumber > 0 ? `${main.bot} #${main.packNumber}` : main.bot)}</span>
          <span className="hidden shrink-0 text-zinc-500 sm:inline">
            {active} active{queued ? ` · ${queued} queued` : ""}
          </span>
        </div>
        <ProgressBar
          value={pct}
          active={main.status === "downloading" || main.status === "extracting"}
          tone={main.status === "downloading" ? "emerald" : main.status === "extracting" ? "indigo" : "amber"}
          className="mt-1 !h-1.5"
        />
      </div>
      <div className="shrink-0 text-right text-xs tabular-nums leading-tight">
        <div className={main.status === "extracting" ? "text-indigo-300" : "text-emerald-300"}>
          {main.status === "downloading"
            ? formatSpeed(speed)
            : main.status === "extracting"
              ? "extracting…"
              : main.status === "waiting_bot"
                ? "waiting for bot"
                : "requesting…"}
        </div>
        <div className="text-zinc-500">{main.status === "downloading" ? `ETA ${formatEta(main.etaSeconds)}` : `${pct.toFixed(0)}%`}</div>
      </div>
    </button>
  );
}
