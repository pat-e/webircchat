import { existsSync, rmSync } from "node:fs";
import { basename, join } from "node:path";
import { AlertManager } from "../alerts";
import { randomUUID } from "node:crypto";
import {
  parseSmartPaste,
  type Transfer,
  type PendingDccOffer,
  type Push,
} from "@webircchat/shared";
import { atom } from "../config";
import { DB } from "../db";
import { DccManager, finishFile, parseDcc, sanitizeFilename, type Offer } from "./DccManager";
import { extractArchive, isSupportedArchive, loadExtractPasswords } from "./extractor";
import { loadQueue, saveQueue, type QueueEntry } from "./queueFile";
interface IRC {
  ready: (id: string, channel: string) => boolean;
  connect: (id: string) => void;
  join: (id: string, channel: string) => void;
  say: (id: string, bot: string, text: string) => void;
  ctcp: (id: string, bot: string, text: string) => void;
  onTransferStarted?: (id: string, bot: string) => void;
  onTransferCompleted?: (id: string, bot: string) => void;
}
const busy = (t: Transfer) =>
  ["requesting", "waiting_bot", "downloading"].includes(t.status);
const pending = (t: Transfer) =>
  busy(t) || t.status === "queued" || t.status === "paused";
const same = (t: Transfer, id: string, bot: string) =>
  t.networkId === id && t.bot.toLowerCase() === bot.toLowerCase();
export class XdccQueueManager {
  items: Transfer[];
  offers = new Map<string, PendingDccOffer>();
  private accepted = new Map<string, Offer>();
  private running = new Map<string, AbortController>();
  private extracting = new Map<string, AbortController>();
  private extractChain: Promise<void> = Promise.resolve();
  private retryAt = new Map<string, number>();
  private forceSsl = new Set<string>();
  private sslFallback = new Set<string>();
  private timer: NodeJS.Timeout;
  private closing = false;
  private saveTimer?: NodeJS.Immediate;
  constructor(
    private db: DB,
    private irc: IRC,
    private push: Push,
    private dcc = new DccManager(),
    private configDir?: string,
    private retryDelayMs = 6000,
    private alerts = new AlertManager(db, push),
  ) {
    this.items = db.transfers();
    if (configDir) this.restore(configDir);
    else
      for (const t of this.items)
        if (busy(t)) this.update(t, { status: "queued", speedBps: 0 });
    for (const t of this.items) {
      if (t.status === "extracting") {
        let localPath = t.localPath;
        if (t.incompletePath && existsSync(t.incompletePath)) {
          const fallbackName = sanitizeFilename(t.filename || basename(t.incompletePath));
          void finishFile(t.incompletePath, this.dcc.dirs.downloadDir, fallbackName)
            .then((moved) =>
              this.update(t, { localPath: moved, incompletePath: null }),
            )
            .catch(() => {});
        }
        this.update(t, {
          status: "completed",
          completedAt: t.completedAt ?? Date.now(),
          localPath,
          statusMessage: "Completed (extraction interrupted on restart)",
          speedBps: 0,
          etaSeconds: null,
        });
      }
    }
    this.timer = setInterval(() => this.tick(), 1000);
  }
  reset() {
    if (this.saveTimer) {
      clearImmediate(this.saveTimer);
      this.saveTimer = undefined;
    }
    for (const ac of this.running.values()) ac.abort();
    this.running.clear();
    for (const ac of this.extracting.values()) ac.abort();
    this.extracting.clear();
    this.offers.clear();
    this.accepted.clear();
    this.retryAt.clear();
    this.forceSsl.clear();
    this.sslFallback.clear();
    this.items = [];
    if (this.configDir) {
      try {
        rmSync(join(this.configDir, "downloads-queue.yml"), { force: true });
      } catch {
        /* ignore */
      }
    }
  }
  private restore(configDir: string) {
    const entries = loadQueue(configDir);
    // Version zero predates the first successful queue snapshot. An upgrade
    // must keep existing work, whereas a later deletion clears the queue.
    const initialized =
      this.db.sql.pragma("user_version", { simple: true }) !== 0;
    const networks = new Set(this.db.networks().map((n) => n.id));
    const known = new Set(this.items.map((t) => t.id));
    for (const row of entries?.values() ?? []) {
      if (
        !known.has(row.id) &&
        networks.has(row.networkId) &&
        row.packNumber > 0
      )
        this.items.push(this.newTransfer(row));
    }
    const cleared = entries === null && initialized;
    this.db.sql.transaction(() => {
      for (const t of this.items) {
        if (!pending(t)) continue;
        const row = entries?.get(t.id);
        const autoResume = row?.autoResume ?? false;
        let status: Transfer["status"] = autoResume ? "queued" : "paused";
        let statusMessage = autoResume
          ? ""
          : "Paused after restart — click Resume to continue";
        if (cleared || (entries && !row)) {
          status = "cancelled";
          statusMessage = cleared
            ? "Cleared (downloads-queue.yml removed)"
            : "Removed from downloads-queue.yml";
        }
        // Avoid writing already-paused rows on every boot.
        if (
          known.has(t.id) &&
          t.status === status &&
          t.statusMessage === statusMessage &&
          t.autoResume === autoResume &&
          !t.error
        )
          continue;
        Object.assign(t, {
          autoResume,
          status,
          statusMessage,
          speedBps: 0,
          etaSeconds: null,
          queuePosition: null,
          error: null,
          updatedAt: Date.now(),
        });
        this.db.saveTransfer(t);
      }
    })();
    // Leave malformed YAML in place for correction. Normalize new IDs and
    // remove stale entries without rewriting an unchanged queue on every boot.
    if (entries === undefined) return;
    const queue = this.items.filter(pending);
    if (
      !initialized ||
      !entries ||
      entries.size !== queue.length ||
      queue.some((t) => !known.has(t.id))
    ) {
      saveQueue(configDir, queue);
      if (!initialized) this.db.sql.pragma("user_version = 1");
    }
  }
  private scheduleSave() {
    if (this.configDir && !this.saveTimer && !this.closing)
      this.saveTimer = setImmediate(() => this.flushQueue());
  }
  private flushQueue() {
    if (!this.configDir || !this.saveTimer) return;
    clearImmediate(this.saveTimer);
    this.saveTimer = undefined;
    try {
      saveQueue(this.configDir, this.items.filter(pending));
    } catch (error) {
      console.warn("Could not save downloads-queue.yml", error);
    }
  }
  close() {
    this.closing = true;
    this.flushQueue();
    clearInterval(this.timer);
    for (const c of this.running.values()) c.abort();
    for (const c of this.extracting.values()) c.abort();
  }
  private update(t: Transfer, p: Partial<Transfer>) {
    if (this.closing) return;
    const wasPending = pending(t);
    const { filename, autoResume } = t;
    Object.assign(t, p, { updatedAt: Date.now() });
    this.db.saveTransfer(t);
    if (
      wasPending !== pending(t) ||
      filename !== t.filename ||
      autoResume !== t.autoResume
    )
      this.scheduleSave();
    this.push("transfer_update", t);
    if (p.status === "completed") {
      this.alerts.resolveByKey(`xdcc:${t.id}`, "Completed");
      const hasMoreFromBot = this.items.some(
        (other) =>
          other.id !== t.id &&
          same(other, t.networkId, t.bot) &&
          (pending(other) || other.status === "extracting"),
      );
      if (!hasMoreFromBot) {
        this.irc.onTransferCompleted?.(t.networkId, t.bot);
      }
    }
  }
  get(id: string) {
    const t = this.items.find((t) => t.id === id);
    if (!t) throw Error("Unknown transfer");
    return t;
  }
  private newTransfer(row: QueueEntry): Transfer {
    return {
      ...row,
      status: "queued",
      receivedBytes: 0,
      totalBytes: null,
      mode: null,
      queuePosition: null,
      statusMessage: "",
      error: null,
      localPath: null,
      incompletePath: null,
      speedBps: 0,
      etaSeconds: null,
      retries: 0,
      createdAt: Date.now(),
      updatedAt: Date.now(),
      completedAt: null,
    };
  }
  enqueue(
    networkId: string,
    channel: string,
    bot: string,
    packNumber: number,
    offer?: Offer,
    ssl = false,
    filename = "",
  ) {
    this.db.network(networkId);
    atom.parse(bot);
    if (channel) atom.parse(channel);
    if (!Number.isSafeInteger(packNumber) || packNumber < (offer ? 0 : 1))
      throw Error("Invalid pack");
    const indexed =
      packNumber > 0 ? this.db.packInfo(networkId, bot, packNumber) : undefined;
    const t = this.newTransfer({
      id: randomUUID(),
      networkId,
      channel,
      bot,
      packNumber,
      filename: filename.trim() || offer?.filename || indexed?.filename || "",
      autoResume: false,
    });
    if (indexed?.sizeBytes && !offer) t.totalBytes = indexed.sizeBytes;
    this.items.push(t);
    this.irc.onTransferStarted?.(networkId, bot);
    if (ssl) this.forceSsl.add(t.id);
    this.update(t, {});
    this.scheduleSave();
    if (offer) this.accepted.set(t.id, offer);
    this.tick();
    return t;
  }
  importSmartPaste(
    text: string,
    networkId?: string,
    channel = "",
    bot = "",
    filename = "",
  ) {
    const { urls, requests } = parseSmartPaste(text, bot);
    for (const r of requests) atom.parse(r.bot);
    for (const url of urls) {
      let n = this.db
        .networks()
        .find(
          (n) =>
            n.host.toLowerCase() === url.host.toLowerCase() &&
            n.port === url.port &&
            n.tls === url.tls,
        );
      n = this.db.saveNetwork(
        {
          ...url,
          autoJoin: [...new Set([...(n?.autoJoin || []), ...url.channels])],
          autoConnect: true,
        },
        n?.id,
      );
      if (!networkId) networkId = n.id;
      if (networkId === n.id) channel ||= url.channels[0] || "";
      this.irc.connect(n.id);
      for (const c of url.channels)
        if ((networkId !== n.id || channel !== c) && this.irc.ready(n.id, ""))
          this.irc.join(n.id, c);
    }
    if (!networkId && requests.length) throw Error("Select a network");
    if (networkId) {
      this.db.network(networkId);
      this.irc.connect(networkId);
      if (channel && this.irc.ready(networkId, ""))
        this.irc.join(networkId, atom.parse(channel));
    }
    return requests.map((r) =>
      this.enqueue(
        networkId!,
        channel,
        r.bot,
        r.packNumber,
        undefined,
        !!r.ssl,
        requests.length === 1 ? filename : "",
      ),
    );
  }
  tick() {
    if (this.closing) return;
    const s = this.db.settings;
    for (const [id, o] of this.offers)
      if (o.expiresAt <= Date.now()) this.reject(id);
    for (const t of this.items)
      if (
        ["requesting", "waiting_bot"].includes(t.status) &&
        !this.running.has(t.id) &&
        Date.now() - t.updatedAt > s.requestTimeoutSec * 1000
      ) {
        if (
          t.status === "requesting" &&
          !this.sslFallback.has(t.id) &&
          (this.forceSsl.has(t.id) || s.preferSslDcc)
        )
          this.sslFallback.add(t.id);
        this.fail(t, "Request timed out");
      }
    const active = this.items.filter(busy);
    for (const t of this.items) {
      if (active.length >= s.maxConcurrentDownloads) break;
      if (
        t.status !== "queued" ||
        this.running.has(t.id) ||
        (this.retryAt.get(t.id) ?? 0) > Date.now() ||
        !this.irc.ready(t.networkId, t.channel) ||
        active.filter((a) => same(a, t.networkId, t.bot)).length >= s.maxPerBot
      )
        continue;
      this.retryAt.delete(t.id);
      const offer = this.accepted.get(t.id);
      if (!offer && !t.packNumber) {
        this.fail(t, "Offer expired", false);
        continue;
      }
      this.update(t, {
        status: "requesting",
        statusMessage: "Requesting",
        error: null,
        queuePosition: null,
      });
      active.push(t);
      if (offer) this.start(t, offer);
      else
        try {
          const useSsl =
            !this.sslFallback.has(t.id) &&
            (this.forceSsl.has(t.id) || s.preferSslDcc);
          this.irc.say(
            t.networkId,
            t.bot,
            `xdcc ${useSsl ? "ssend" : "send"} #${t.packNumber}`,
          );
        } catch (e) {
          this.fail(t, String(e));
        }
    }
  }
  private fail(t: Transfer, error: string, retry = true) {
    const again =
      retry && t.packNumber > 0 && t.retries < this.db.settings.retryCount;
    if (again && this.retryDelayMs > 0)
      this.retryAt.set(t.id, Date.now() + this.retryDelayMs);
    else this.retryAt.delete(t.id);
    if (!again && !this.closing)
      this.alerts.raise({
        category: "download",
        key: `xdcc:${t.id}`,
        title: "Download failed",
        networkId: t.networkId,
        networkName: this.db.network(t.networkId).name,
        target: t.bot,
        message: `${t.filename || (t.packNumber > 0 ? `${t.bot} #${t.packNumber}` : t.bot)}: ${error}`,
      });
    this.update(t, {
      status: again ? "queued" : "failed",
      retries: t.retries + Number(again),
      error,
      statusMessage:
        again && this.retryDelayMs > 0
          ? `${error} — retrying in ${Math.ceil(this.retryDelayMs / 1000)}s`
          : error,
      speedBps: 0,
      etaSeconds: null,
    });
  }
  notice(id: string, bot: string, text: string) {
    const t = this.items.find(
      (t) =>
        (t.status === "requesting" || t.status === "waiting_bot") &&
        same(t, id, bot) &&
        !this.running.has(t.id),
    );
    if (!t) return;
    if (/invalid pack|no such pack|pack .*not found/i.test(text))
      this.fail(t, text, false);
    else if (
      t.status === "requesting" &&
      !this.sslFallback.has(t.id) &&
      (this.forceSsl.has(t.id) || this.db.settings.preferSslDcc) &&
      /unknown|invalid command|not supported|unsupported|try.*xdcc send|usage.*xdcc/i.test(
        text,
      )
    ) {
      this.sslFallback.add(t.id);
      this.update(t, {
        statusMessage: "Bot does not support SSEND — falling back to plain DCC",
      });
      try {
        this.irc.say(t.networkId, t.bot, "xdcc send #" + t.packNumber);
      } catch (e) {
        this.fail(t, String(e));
      }
    } else if (
      t.status === "requesting" &&
      /unknown|invalid command|not supported|unsupported/i.test(text)
    ) {
      this.fail(t, text, false);
    } else if (/queue|slots? full|already requested|sending you/i.test(text))
      this.update(t, {
        status: "waiting_bot",
        queuePosition:
          Number(text.match(/position\D{0,15}(\d+)/i)?.[1]) || null,
        statusMessage: text,
      });
  }
  handleDcc(networkId: string, bot: string, text: string) {
    const o = parseDcc(networkId, bot, text);
    if (o.accept) return this.dcc.accept(o);
    const matches = this.items.filter(
      (t) =>
        same(t, networkId, bot) &&
        !this.running.has(t.id) &&
        !this.accepted.has(t.id),
    );
    const t = matches.find(busy) || matches.find((t) => t.status === "queued");
    if (t) this.assign(t, o);
    else if (this.db.settings.autoAcceptPolicy === "all")
      this.enqueue(networkId, "", bot, 0, o);
    else {
      const pending = {
        ...o,
        id: randomUUID(),
        expiresAt: Date.now() + this.db.settings.requestTimeoutSec * 1000,
      };
      this.offers.set(pending.id, pending);
      this.push("pending_offer", pending);
    }
  }
  reject(id: string) {
    this.offers.delete(id);
    this.push("offer_removed", id);
  }
  accept(id: string) {
    const o = this.offers.get(id);
    if (!o || o.expiresAt < Date.now()) throw Error("Offer expired");
    this.reject(id);
    return this.enqueue(o.networkId, "", o.bot, 0, o);
  }
  private assign(t: Transfer, o: Offer) {
    if (busy(t)) this.start(t, o);
    else {
      this.accepted.set(t.id, o);
      this.tick();
    }
  }
  private async start(t: Transfer, o: Offer) {
    this.accepted.delete(t.id);
    this.irc.onTransferStarted?.(t.networkId, t.bot);
    const c = new AbortController();
    this.running.set(t.id, c);
    const willExtract =
      this.db.settings.autoExtract && isSupportedArchive(o.filename);
    try {
      const result = await this.dcc.receive(
        o,
        this.db.settings,
        (line) => this.irc.ctcp(t.networkId, t.bot, line),
        (p) => {
          if (!c.signal.aborted) this.update(t, p);
        },
        c.signal,
        willExtract,
      );
      if (!c.signal.aborted) {
        if (
          this.db.settings.autoExtract &&
          result.localPath &&
          isSupportedArchive(result.localPath)
        ) {
          this.update(t, {
            ...result,
            status: "extracting",
            speedBps: 0,
            etaSeconds: null,
            statusMessage: "Queued for extraction…",
            queuePosition: null,
          });
          this.enqueueExtract(t, result.localPath, Boolean(result.incompletePath));
        } else {
          let localPath = result.localPath;
          if (result.incompletePath && existsSync(result.incompletePath)) {
            localPath = await finishFile(
              result.incompletePath,
              this.dcc.dirs.downloadDir,
              sanitizeFilename(t.filename || basename(result.incompletePath)),
            );
          }
          this.update(t, {
            ...result,
            localPath,
            incompletePath: null,
            status: "completed",
            completedAt: Date.now(),
            speedBps: 0,
            etaSeconds: 0,
            statusMessage: "Completed",
            queuePosition: null,
          });
        }
      }
    } catch (e) {
      if (!c.signal.aborted) this.fail(t, String(e));
    } finally {
      this.running.delete(t.id);
      this.tick();
    }
  }
  private enqueueExtract(t: Transfer, archivePath: string, inIncomplete: boolean) {
    const ac = new AbortController();
    this.extracting.set(t.id, ac);
    const { downloadDir, incompleteDir } = this.dcc.dirs;
    const moveArchiveToDownloads = async () => {
      if (!inIncomplete || !existsSync(archivePath)) return archivePath;
      return finishFile(
        archivePath,
        downloadDir,
        sanitizeFilename(t.filename || basename(archivePath)),
      );
    };
    this.extractChain = this.extractChain
      .then(async () => {
        if (this.closing || ac.signal.aborted || !this.items.includes(t)) return;
        const deleteSource = this.db.settings.deleteArchiveAfterExtract;
        const passwords = loadExtractPasswords(this.configDir);
        try {
          const res = await extractArchive(archivePath, downloadDir, {
            deleteSource,
            stagingDir: incompleteDir,
            passwords,
            signal: ac.signal,
            onProgress: (msg) => {
              if (!this.closing && !ac.signal.aborted) {
                this.update(t, { statusMessage: msg });
              }
            },
          });
          if (this.closing || ac.signal.aborted) return;
          const finalArchivePath = res.sourceDeleted
            ? res.outputPath
            : await moveArchiveToDownloads();
          this.update(t, {
            status: "completed",
            completedAt: Date.now(),
            localPath: finalArchivePath,
            incompletePath: null,
            speedBps: 0,
            etaSeconds: 0,
            error: null,
            statusMessage: res.sourceDeleted
              ? `Completed · Extracted to ${basename(res.outputPath)} (source deleted)`
              : `Completed · Extracted to ${basename(res.outputPath)}`,
          });
        } catch (err) {
          if (this.closing || ac.signal.aborted) return;
          const reason = err instanceof Error ? err.message : String(err);
          const safeArchivePath = await moveArchiveToDownloads().catch(() => archivePath);
          this.alerts.raise({
            category: "download",
            key: `extract:${t.id}`,
            title: "Archive extraction failed",
            networkId: t.networkId,
            networkName: this.db.network(t.networkId).name,
            target: t.bot,
            message: `${t.filename || basename(archivePath)}: ${reason}`,
          });
          this.update(t, {
            status: "completed",
            completedAt: Date.now(),
            localPath: safeArchivePath,
            incompletePath: null,
            speedBps: 0,
            etaSeconds: 0,
            statusMessage: `Completed (extraction failed: ${reason})`,
          });
        } finally {
          this.extracting.delete(t.id);
        }
      })
      .catch(() => {
        this.extracting.delete(t.id);
      });
  }
  private stop(t: Transfer, status: "paused" | "cancelled") {
    const { id } = t;
    if (!pending(t) || t.status === status) return;
    this.running.get(id)?.abort();
    this.accepted.delete(id);
    this.retryAt.delete(id);
    this.sslFallback.delete(id);
    if (status === "cancelled") this.forceSsl.delete(id);
    const notifyBot = busy(t) && this.irc.ready(t.networkId, "");
    const command = t.status === "waiting_bot" ? "xdcc remove" : "xdcc cancel";
    this.update(t, {
      status,
      speedBps: 0,
      etaSeconds: null,
      queuePosition: null,
      statusMessage: status === "paused" ? "Paused" : "Cancelled",
    });
    if (notifyBot) this.irc.say(t.networkId, t.bot, command);
  }
  cancel(id: string) {
    this.stop(this.get(id), "cancelled");
    this.alerts.resolveByKey(`xdcc:${id}`, "Cancelled");
  }
  pause(id: string) {
    const t = this.get(id);
    this.stop(t, "paused");
    this.tick();
    return t;
  }
  private resumePaused(items: Transfer[]) {
    const networks = new Map<string, Set<string>>();
    for (const t of items) {
      if (t.status !== "paused") continue;
      this.update(t, { status: "queued", statusMessage: "", error: null });
      const channels = networks.get(t.networkId) ?? new Set<string>();
      if (t.channel) channels.add(t.channel);
      networks.set(t.networkId, channels);
    }
    for (const [id, channels] of networks) {
      if (!this.irc.ready(id, "")) this.irc.connect(id);
      else
        for (const channel of channels)
          if (!this.irc.ready(id, channel)) this.irc.join(id, channel);
    }
    this.tick();
  }
  resume(id: string) {
    const t = this.get(id);
    this.resumePaused([t]);
    return t;
  }
  resumeAll() {
    this.resumePaused(this.items);
  }
  setAutoResume(id: string, enabled: boolean) {
    const t = this.get(id);
    if (!pending(t)) throw Error("Transfer is finished");
    if (t.autoResume !== enabled) this.update(t, { autoResume: enabled });
    return t;
  }
  setAutoResumeAll(enabled: boolean) {
    for (const t of this.items)
      if (pending(t) && t.autoResume !== enabled)
        this.update(t, { autoResume: enabled });
  }
  retry(id: string) {
    const t = this.get(id);
    if (!["failed", "cancelled"].includes(t.status) || !t.packNumber)
      throw Error("Cannot retry");
    this.alerts.resolveByKey(`xdcc:${id}`, "Retrying");
    this.retryAt.delete(t.id);
    this.sslFallback.delete(t.id);
    this.update(t, {
      status: "queued",
      statusMessage: "",
      retries: 0,
      error: null,
    });
    this.tick();
    return t;
  }
  remove(id: string) {
    this.stop(this.get(id), "cancelled");
    this.extracting.get(id)?.abort();
    this.extracting.delete(id);
    this.alerts.resolveByKey(`xdcc:${id}`, "Removed");
    this.forceSsl.delete(id);
    this.sslFallback.delete(id);
    this.items = this.items.filter((t) => t.id !== id);
    this.db.sql.prepare("DELETE FROM xdcc_transfers WHERE id=?").run(id);
    this.push("transfer_removed", id);
  }
  clear() {
    for (const t of this.items) if (t.status === "completed") this.remove(t.id);
  }
}
