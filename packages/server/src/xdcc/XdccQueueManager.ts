import { randomUUID } from "node:crypto";
import {
  parseSmartPaste,
  type Transfer,
  type PendingDccOffer,
  type Push,
} from "@webircchat/shared";
import { atom } from "../config";
import { DB } from "../db";
import { DccManager, parseDcc, type Offer } from "./DccManager";
interface IRC {
  ready: (id: string, channel: string) => boolean;
  connect: (id: string) => void;
  join: (id: string, channel: string) => void;
  say: (id: string, bot: string, text: string) => void;
  ctcp: (id: string, bot: string, text: string) => void;
}
const busy = (t: Transfer) =>
  ["requesting", "waiting_bot", "downloading"].includes(t.status);
const same = (t: Transfer, id: string, bot: string) =>
  t.networkId === id && t.bot.toLowerCase() === bot.toLowerCase();
export class XdccQueueManager {
  items: Transfer[];
  offers = new Map<string, PendingDccOffer>();
  private accepted = new Map<string, Offer>();
  private running = new Map<string, AbortController>();
  private timer: NodeJS.Timeout;
  private closed = false;
  constructor(
    private db: DB,
    private irc: IRC,
    private push: Push,
    private dcc = new DccManager(),
  ) {
    this.items = db.transfers();
    for (const t of this.items)
      if (busy(t)) this.update(t, { status: "queued", speedBps: 0 });
    this.timer = setInterval(() => this.tick(), 1000);
  }
  close() {
    this.closed = true;
    clearInterval(this.timer);
    for (const c of this.running.values()) c.abort();
  }
  private update(t: Transfer, p: Partial<Transfer>) {
    if (this.closed) return;
    Object.assign(t, p, { updatedAt: Date.now() });
    this.db.saveTransfer(t);
    this.push("transfer_update", t);
  }
  get(id: string) {
    const t = this.items.find((t) => t.id === id);
    if (!t) throw Error("Unknown transfer");
    return t;
  }
  enqueue(
    networkId: string,
    channel: string,
    bot: string,
    packNumber: number,
    offer?: Offer,
  ) {
    this.db.network(networkId);
    atom.parse(bot);
    if (channel) atom.parse(channel);
    if (!Number.isSafeInteger(packNumber) || packNumber < (offer ? 0 : 1))
      throw Error("Invalid pack");
    const t: Transfer = {
      id: randomUUID(),
      networkId,
      channel,
      bot,
      packNumber,
      filename: "",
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
    this.items.push(t);
    this.update(t, {});
    if (offer) this.accepted.set(t.id, offer);
    this.tick();
    return t;
  }
  importSmartPaste(text: string, networkId?: string, channel = "", bot = "") {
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
      this.enqueue(networkId!, channel, r.bot, r.packNumber),
    );
  }
  tick() {
    if (this.closed) return;
    const s = this.db.settings;
    for (const [id, o] of this.offers)
      if (o.expiresAt <= Date.now()) this.reject(id);
    for (const t of this.items)
      if (
        ["requesting", "waiting_bot"].includes(t.status) &&
        !this.running.has(t.id) &&
        Date.now() - t.updatedAt > s.requestTimeoutSec * 1000
      )
        this.fail(t, "Request timed out");
    const active = this.items.filter(busy);
    for (const t of this.items) {
      if (active.length >= s.maxConcurrentDownloads) break;
      if (
        t.status !== "queued" ||
        this.running.has(t.id) ||
        !this.irc.ready(t.networkId, t.channel) ||
        active.filter((a) => same(a, t.networkId, t.bot)).length >= s.maxPerBot
      )
        continue;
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
          this.irc.say(t.networkId, t.bot, "xdcc send #" + t.packNumber);
        } catch (e) {
          this.fail(t, String(e));
        }
    }
  }
  private fail(t: Transfer, error: string, retry = true) {
    const again =
      retry && t.packNumber > 0 && t.retries < this.db.settings.retryCount;
    this.update(t, {
      status: again ? "queued" : "failed",
      retries: t.retries + Number(again),
      error,
      statusMessage: error,
      speedBps: 0,
      etaSeconds: null,
    });
  }
  notice(id: string, bot: string, text: string) {
    const t = this.items.find(
      (t) =>
        same(t, id, bot) &&
        ["requesting", "waiting_bot"].includes(t.status) &&
        !this.running.has(t.id),
    );
    if (!t) return;
    if (/invalid pack|no such pack|pack .*not found/i.test(text))
      this.fail(t, text, false);
    else if (/queue|slots? full|already requested|sending you/i.test(text))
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
    const c = new AbortController();
    this.running.set(t.id, c);
    try {
      const result = await this.dcc.receive(
        o,
        this.db.settings,
        (line) => this.irc.ctcp(t.networkId, t.bot, line),
        (p) => {
          if (!c.signal.aborted) this.update(t, p);
        },
        c.signal,
      );
      if (!c.signal.aborted)
        this.update(t, {
          ...result,
          status: "completed",
          completedAt: Date.now(),
          speedBps: 0,
          etaSeconds: 0,
          statusMessage: "Completed",
          queuePosition: null,
        });
    } catch (e) {
      if (!c.signal.aborted) this.fail(t, String(e));
    } finally {
      this.running.delete(t.id);
      this.tick();
    }
  }
  cancel(id: string) {
    const t = this.get(id);
    if (!busy(t) && t.status !== "queued") return;
    this.running.get(id)?.abort();
    this.accepted.delete(id);
    if (busy(t) && this.irc.ready(t.networkId, ""))
      this.irc.say(
        t.networkId,
        t.bot,
        t.status === "waiting_bot" ? "xdcc remove" : "xdcc cancel",
      );
    this.update(t, {
      status: "cancelled",
      speedBps: 0,
      etaSeconds: null,
      statusMessage: "Cancelled",
    });
  }
  retry(id: string) {
    const t = this.get(id);
    if (!["failed", "cancelled"].includes(t.status) || !t.packNumber)
      throw Error("Cannot retry");
    this.update(t, { status: "queued", retries: 0, error: null });
    this.tick();
    return t;
  }
  remove(id: string) {
    this.cancel(id);
    this.items = this.items.filter((t) => t.id !== id);
    this.db.sql.prepare("DELETE FROM xdcc_transfers WHERE id=?").run(id);
    this.push("transfer_removed", id);
  }
  clear() {
    for (const t of this.items) if (t.status === "completed") this.remove(t.id);
  }
}
