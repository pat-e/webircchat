import { randomUUID } from "node:crypto";
import type { Alert, Push } from "@webircchat/shared";
import type { DB } from "./db";

type Details = Pick<
  Alert,
  | "key"
  | "category"
  | "networkId"
  | "networkName"
  | "target"
  | "title"
  | "message"
>;
type RaiseOptions = Pick<Details, "key" | "category" | "title" | "message"> &
  Partial<Pick<Details, "networkId" | "networkName" | "target">> & {
    delayMs?: number;
  };

export class AlertManager {
  private pending = new Map<
    string,
    { details: Details; timer: NodeJS.Timeout }
  >();

  constructor(
    private db: DB,
    private push: Push,
  ) {}

  list() {
    return this.db.alerts();
  }

  raise({ delayMs = 0, ...opts }: RaiseOptions) {
    const details: Details = {
      networkId: null,
      networkName: "",
      target: "",
      ...opts,
    };
    const { key } = details;
    if (delayMs > 0) {
      // Keep the first deadline so repeated errors can't postpone an alert forever.
      const existing = this.pending.get(key);
      if (existing) {
        existing.details = details;
        return;
      }
      const timer = setTimeout(() => {
        const entry = this.pending.get(key);
        this.pending.delete(key);
        if (entry) this.publish(entry.details);
      }, delayMs);
      this.pending.set(key, { details, timer });
      return;
    }
    this.cancelPending(key);
    this.publish(details);
  }

  cancelPending(key: string) {
    clearTimeout(this.pending.get(key)?.timer);
    this.pending.delete(key);
  }

  private publish(details: Details) {
    const old = this.db.activeAlerts().find((a) => a.key === details.key);
    const now = Date.now();
    const alert: Alert = {
      ...details,
      id: old?.id ?? randomUUID(),
      status: "active",
      count: (old?.count ?? 0) + 1,
      createdAt: old?.createdAt ?? now,
      updatedAt: now,
      resolvedAt: null,
      resolutionNote: null,
    };
    this.db.saveAlert(alert);
    const pruned = !old && this.db.pruneAlerts();
    this.push("alert_update", alert);
    if (pruned) this.push("alerts_sync", this.list());
    this.push("error", `${alert.networkName || alert.title}: ${alert.message}`);
  }

  resolveByKey(key: string, note: string) {
    this.resolveMatching((a) => a.key === key, note);
  }

  resolveMatching(matches: (a: Details) => boolean, note: string) {
    for (const [key, entry] of this.pending)
      if (matches(entry.details)) this.cancelPending(key);
    this.finish(matches, "resolved", note);
  }

  private finish(
    matches: (a: Alert) => boolean,
    status: "resolved" | "acknowledged",
    note: string,
  ) {
    const now = Date.now();
    for (const a of this.db.activeAlerts()) {
      if (!matches(a)) continue;
      const updated = {
        ...a,
        status,
        resolutionNote: note,
        resolvedAt: now,
        updatedAt: now,
      };
      this.db.saveAlert(updated);
      this.push("alert_update", updated);
    }
  }

  ack(id: string) {
    this.finish((a) => a.id === id, "acknowledged", "Acknowledged");
  }

  ackAll() {
    this.finish(() => true, "acknowledged", "Acknowledged");
  }

  purge({
    olderThanDays,
    includeActive,
  }: {
    olderThanDays?: number | null;
    includeActive?: boolean;
  }) {
    if (includeActive) this.close();
    const cutoff =
      olderThanDays == null ? Infinity : Date.now() - olderThanDays * 86400000;
    this.db.deleteAlerts(
      this.list()
        .filter(
          (a) =>
            includeActive || (a.status !== "active" && a.updatedAt < cutoff),
        )
        .map((a) => a.id),
    );
    this.push("alerts_sync", this.list());
  }

  exportText() {
    const all = this.list();
    const iso = (ms: number) => new Date(ms).toISOString();
    const lines = ["webircchat Alerts", `Exported ${iso(Date.now())}`];
    for (const current of [true, false]) {
      lines.push("", current ? "CURRENT ALERTS" : "HISTORY");
      for (const a of all) {
        if ((a.status === "active") !== current) continue;
        const context = [a.networkName, a.target].filter(Boolean).join(" / ");
        lines.push(
          "",
          `${iso(a.createdAt)} [${a.status}] ${a.title} ×${a.count}`,
          context,
          a.message,
          `Updated ${iso(a.updatedAt)}`,
        );
        if (a.resolutionNote) lines.push(a.resolutionNote);
      }
    }
    return lines.join("\n") + "\n";
  }

  close() {
    for (const key of this.pending.keys()) this.cancelPending(key);
  }
}
