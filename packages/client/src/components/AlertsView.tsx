import { useState } from "react";
import { Bell, CheckCircle2, Download, History } from "lucide-react";
import type { Alert } from "@webircchat/shared";
import { api } from "../lib/api";
import { redactForStream } from "../lib/format";
import { guard, useStore } from "../lib/store";
import { Badge, Btn, Card, Empty, inputCls, PageHeader } from "./ui";

const time = (ms: number) => new Date(ms).toLocaleString();

function AlertRow({ alert: a, streamerMode }: { alert: Alert; streamerMode: boolean }) {
  const active = a.status === "active";
  const notice = active && a.category === "debug";
  const resolved = a.status === "resolved";
  return (
    <li className="flex items-start gap-3 py-4 first:pt-0 last:pb-0">
      <div className="min-w-0 flex-1 space-y-1.5 text-sm [overflow-wrap:anywhere]">
        <div className="flex flex-wrap items-center gap-2">
          <Badge tone={notice ? "sky" : active ? "red" : resolved ? "emerald" : "zinc"}>
            {notice ? "Notice" : active ? "Active" : resolved ? "Resolved" : "Acknowledged"}
          </Badge>
          <strong className="font-semibold text-zinc-100">{a.title}</strong>
          {a.count > 1 && <Badge>×{a.count}</Badge>}
          <span className="text-zinc-400">{[a.networkName, a.target].filter(Boolean).join(" / ")}</span>
        </div>
        <p className="whitespace-pre-wrap text-zinc-300">{streamerMode ? redactForStream(a.message) : a.message}</p>
        {resolved && <p className="text-emerald-400">{a.resolutionNote}</p>}
        <p className="text-xs text-zinc-400">
          {time(a.createdAt)}
          {a.resolvedAt != null
            ? ` · ${resolved ? "Resolved" : "Acknowledged"} ${time(a.resolvedAt)}`
            : a.count > 1 && ` · Last seen ${time(a.updatedAt)}`}
        </p>
      </div>
      {active && <Btn onClick={() => guard(api.ackAlert(a.id))}>Ack</Btn>}
    </li>
  );
}

export function AlertsView() {
  const alerts = useStore((s) => s.alerts);
  const streamerMode = useStore((s) => s.prefs.streamerMode);
  const [age, setAge] = useState("30");
  const current = alerts.filter((a) => a.status === "active");
  const history = alerts.filter((a) => a.status !== "active");
  return (
    <>
      <PageHeader title="Alerts" icon={<Bell size={18} />} />
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto max-w-6xl space-y-4 p-3 sm:p-5">
          <div className="flex flex-wrap items-center gap-2">
            <Btn onClick={() => guard(api.exportAlerts())}>
              <Download size={15} />
              Export as TXT
            </Btn>
            <label className="flex flex-wrap items-center gap-2 text-sm text-zinc-400">
              Purge history
              <select className={inputCls + " w-auto"} value={age} onChange={(e) => setAge(e.target.value)}>
                {[30, 60, 90].map((days) => (
                  <option key={days} value={days}>
                    older than {days} days
                  </option>
                ))}
                <option value="all">all</option>
              </select>
            </label>
            <Btn
              disabled={!history.length}
              onClick={() => guard(api.purgeAlerts({ olderThanDays: age === "all" ? null : Number(age) }))}
            >
              Purge
            </Btn>
            {!!current.length && <Btn onClick={() => guard(api.ackAllAlerts())}>Ack all</Btn>}
            {!!alerts.length && (
              <Btn
                kind="dangerGhost"
                onClick={() => {
                  if (window.confirm("Clear all active alerts and history?"))
                    void guard(api.purgeAlerts({ includeActive: true }));
                }}
              >
                Clear all
              </Btn>
            )}
          </div>
          <Card title={`Current (${current.length})`} icon={<Bell size={16} />}>
            {current.length ? (
              <ul className="divide-y divide-zinc-800">
                {current.map((a) => (
                  <AlertRow key={a.id} alert={a} streamerMode={streamerMode} />
                ))}
              </ul>
            ) : (
              <Empty icon={<CheckCircle2 size={26} />} title="No active alerts." />
            )}
          </Card>
          <Card title={`History (${history.length})`} icon={<History size={16} />}>
            {history.length ? (
              <ul className="divide-y divide-zinc-800">
                {history.map((a) => (
                  <AlertRow key={a.id} alert={a} streamerMode={streamerMode} />
                ))}
              </ul>
            ) : (
              <Empty icon={<History size={26} />} title="No past alerts." />
            )}
          </Card>
        </div>
      </div>
    </>
  );
}
