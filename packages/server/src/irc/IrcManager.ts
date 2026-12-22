import { rmSync } from "node:fs";
import { join } from "node:path";
import type { AlertManager } from "../alerts";
import {
  DEFAULT_CTCP_VERSION,
  STATUS,
  isXdccAnnounce,
  parsePackAnnouncements,
  parseWaitDurationSeconds,
  type Message,
  type NetworkState,
  type NickServRequest,
  type BufferState,
  type Push,
  type User,
} from "@webircchat/shared";
import { DB, maskNickServCommand, maskNickServReply } from "../db";
import type { UiPrefsStore } from "../uiPrefs";
import { saveSession, uniqueChannels, type Session } from "../session";
import { atom, line } from "../config";
import type { XdccQueueManager } from "../xdcc/XdccQueueManager";
const { Client } = require("irc-framework");
const eq = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();
const channel = (name: string) => /^[#&]/.test(name);
const BAN_OR_FLOOD_RE =
  /\b(?:[kgqz]-?lined?|akill(?:ed)?|gline|kline|zline|qline|banned|throttl(?:ed|ing)|reconnecting too fast|connecting too fast|too many connections|excess flood|flood(?:ing)?|blacklisted|session limit exceeded|kill(?:ed)? by)\b/i;
export class IrcManager {
  queue!: XdccQueueManager;
  states = new Map<string, NetworkState>();
  private clients = new Map<string, any>();
  private reconnects = new Map<string, NodeJS.Timeout>();
  private recentDisconnects = new Map<string, number[]>();
  private pruneTimers = new Map<string, NodeJS.Timeout>();
  private pendingAutoJoins = new Map<
    string,
    { channels: Set<string>; timer?: NodeJS.Timeout }
  >();
  private userlists = new Set<string>();
  private listPending = new Set<string>();
  private verifySubmitted = new Set<string>();
  private recentlyCompletedBots = new Map<string, number>();
  private debugOverlay = new Map<
    number,
    { networkId: string; target: string; rawText: string; maskedText: string }
  >();
  pruneGraceMs = 10_000;
  identifyJoinWaitMs = 4_000;
  private closing = false;
  private saveTimer?: NodeJS.Timeout;
  constructor(
    private db: DB,
    private push: Push,
    private configDir: string,
    private session: Session,
    private alerts: AlertManager,
    private uiPrefs?: UiPrefsStore,
  ) {}
  state(id: string): NetworkState {
    let s = this.states.get(id);
    if (!s) {
      s = {
        networkId: id,
        nick: this.db.network(id).nick,
        status: "disconnected",
        buffers: [],
      };
      this.states.set(id, s);
      this.buffer(id, STATUS);
    }
    return s;
  }
  private buffer(id: string, target: string) {
    const s = this.state(id);
    const lower = target.toLowerCase();
    let b = s.buffers.find((b) => b.target.toLowerCase() === lower);
    if (!b) {
      b = {
        target,
        topic: "",
        joined: false,
        users: [],
        mentions: 0,
        unread: 0,
        announceUnread: 0,
      };
      s.buffers.push(b);
    }
    return b;
  }
  private publish(id: string, b: BufferState) {
    this.push("channel_update", { networkId: id, ...b });
  }
  read(id: string, target: string) {
    const b = this.buffer(id, target);
    b.unread = b.announceUnread = b.mentions = 0;
    this.publish(id, b);
  }
  onTransferStarted(id: string, bot: string) {
    if (!bot) return;
    this.recentlyCompletedBots.delete(`${id}\n${bot.toLowerCase()}`);
  }
  onTransferCompleted(id: string, bot: string) {
    if (!bot || bot === STATUS || channel(bot) || eq(bot, "NickServ")) return;
    const protectKey = `${id}/${bot.toLowerCase()}`;
    if (this.uiPrefs?.get().keepUnread.includes(protectKey)) return;
    this.recentlyCompletedBots.set(`${id}\n${bot.toLowerCase()}`, Date.now() + 15_000);
    const s = this.states.get(id);
    if (!s) return;
    const next = s.buffers.filter((b) => !eq(b.target, bot));
    if (next.length !== s.buffers.length) {
      s.buffers = next;
      this.push("network_state", s);
    }
  }
  ready(id: string, target: string) {
    return (
      this.state(id).status === "connected" &&
      (!target || !channel(target) || this.buffer(id, target).joined)
    );
  }
  private log(
    networkId: string,
    target: string,
    type: Message["type"],
    fromNick: string,
    text: string,
  ) {
    const s = this.state(networkId),
      b = this.buffer(networkId, target);
    const rawText = text;
    if (eq(target, "NickServ")) {
      text = eq(fromNick, s.nick)
        ? maskNickServCommand(text)
        : maskNickServReply(text, this.db.nickServSecrets(networkId));
    }
    const incoming =
      !eq(fromNick, s.nick) && ["privmsg", "notice", "action"].includes(type);
    const isChannel = channel(target);
    const isMention =
      incoming &&
      type !== "notice" &&
      ((target !== STATUS && !isChannel) ||
        text.toLowerCase().includes(s.nick.toLowerCase()));
    const detectedPacks =
      isChannel && incoming ? parsePackAnnouncements(text, fromNick) : [];
    const announce =
      isChannel &&
      incoming &&
      !isMention &&
      isXdccAnnounce({ type, text, detectedPacks });
    if (incoming && !(target === STATUS && type === "notice")) b.unread++;
    if (announce) b.announceUnread = (b.announceUnread ?? 0) + 1;
    if (isMention) b.mentions++;
    const saved = this.db.message({
      networkId,
      target: b.target,
      type,
      fromNick,
      text,
      isMention,
      detectedPacks,
      timestamp: Date.now(),
    });
    if (this.db.settings.debugShowPasswords && rawText !== text) {
      this.debugOverlay.set(saved.id, {
        networkId,
        target: b.target,
        rawText,
        maskedText: text,
      });
      if (this.debugOverlay.size > 200) {
        const oldest = this.debugOverlay.keys().next().value;
        if (oldest !== undefined) this.debugOverlay.delete(oldest);
      }
      this.push("message", { ...saved, text: rawText });
    } else {
      this.push("message", saved);
    }
    this.publish(networkId, b);
  }
  applyDebugOverlay(messages: Message[]): Message[] {
    if (!this.db.settings.debugShowPasswords || !this.debugOverlay.size)
      return messages;
    return messages.map((m) => {
      const entry = this.debugOverlay.get(m.id);
      return entry ? { ...m, text: entry.rawText } : m;
    });
  }
  scrubDebugOverlay() {
    if (!this.debugOverlay.size) return;
    const updates = [...this.debugOverlay.entries()].map(([id, entry]) => ({
      id,
      networkId: entry.networkId,
      target: entry.target,
      text: entry.maskedText,
    }));
    this.debugOverlay.clear();
    this.push("messages_masked", updates);
  }
  private pruneKey(networkId: string, bot: string, ch?: string) {
    return `${networkId}\n${(ch || "*").toLowerCase()}\n${bot.toLowerCase()}`;
  }
  private scheduleBotPrune(networkId: string, bot: string, ch?: string) {
    const key = this.pruneKey(networkId, bot, ch);
    clearTimeout(this.pruneTimers.get(key));
    const t = setTimeout(() => {
      this.pruneTimers.delete(key);
      const s = this.states.get(networkId);
      if (!s || s.status !== "connected") return;
      if (ch) {
        const b = s.buffers.find((x) => eq(x.target, ch));
        if (!b || !b.joined || b.users.some((u) => eq(u.nick, bot))) return;
        this.db.pruneBotPacks(networkId, bot, ch);
      } else {
        const present = s.buffers.some(
          (b) => b.joined && b.users.some((u) => eq(u.nick, bot)),
        );
        if (!present) this.db.pruneBotPacks(networkId, bot);
      }
    }, this.pruneGraceMs);
    t.unref?.();
    this.pruneTimers.set(key, t);
  }
  private cancelBotPrune(networkId: string, bot: string, ch?: string) {
    for (const target of ch ? [ch, "*"] : ["*"]) {
      const key = this.pruneKey(networkId, bot, target);
      const t = this.pruneTimers.get(key);
      if (t) {
        clearTimeout(t);
        this.pruneTimers.delete(key);
      }
    }
  }
  private clearAutoJoins(id: string) {
    const entry = this.pendingAutoJoins.get(id);
    if (!entry) return;
    clearTimeout(entry.timer);
    this.pendingAutoJoins.delete(id);
  }
  private deferAutoJoins(id: string, channels: string[]) {
    this.clearAutoJoins(id);
    if (!channels.length) return;
    const entry = {
      channels: new Set(channels),
      timer: setTimeout(() => this.flushAutoJoins(id), this.identifyJoinWaitMs),
    };
    this.pendingAutoJoins.set(id, entry);
  }
  private flushAutoJoins(id: string) {
    const entry = this.pendingAutoJoins.get(id);
    if (!entry) return;
    clearTimeout(entry.timer);
    this.pendingAutoJoins.delete(id);
    const c = this.clients.get(id);
    if (!c || this.state(id).status !== "connected") return;
    for (const target of entry.channels)
      if (channel(target) && !this.buffer(id, target).joined) c.join(target);
  }
  private clearNetworkPrunes(networkId: string) {
    const prefix = networkId + "\n";
    for (const [k, t] of this.pruneTimers) {
      if (k.startsWith(prefix)) {
        clearTimeout(t);
        this.pruneTimers.delete(k);
      }
    }
    for (const k of this.userlists) {
      if (k.startsWith(prefix)) this.userlists.delete(k);
    }
  }
  isBotPresent(networkId: string, bot: string, ch?: string): boolean {
    const s = this.states.get(networkId);
    if (!s || s.status !== "connected") return true;
    if (ch) {
      if (!this.userlists.has(`${networkId}\n${ch.toLowerCase()}`)) return true;
      const b = s.buffers.find((x) => eq(x.target, ch));
      if (!b || !b.joined) return true;
      return b.users.some((u) => eq(u.nick, bot));
    }
    return s.buffers.some((b) => b.joined && b.users.some((u) => eq(u.nick, bot)));
  }
  // Keep desired membership across socket closes and unacknowledged rejoins.
  private updateSession(
    id: string,
    connected: boolean,
    target?: string,
    joined?: boolean,
  ) {
    if (this.closing) return;
    let channels = this.session.get(id)?.channels ?? [];
    if (target)
      channels = joined
        ? uniqueChannels([...channels, target])
        : channels.filter((name) => !eq(name, target));
    this.session.set(id, { connected, channels });
    clearTimeout(this.saveTimer);
    this.saveTimer = setTimeout(() => this.flushSession(), 300);
  }
  private flushSession() {
    if (!this.saveTimer || this.closing) return;
    clearTimeout(this.saveTimer);
    this.saveTimer = undefined;
    try {
      saveSession(this.configDir, this.db.networks(), this.session);
    } catch (error) {
      console.warn("Could not save session.yml", error);
    }
  }
  disconnect(id: string) {
    this.alerts.cancelPending(`conn:${id}`);
    this.clearNetworkPrunes(id);
    this.clearAutoJoins(id);
    clearTimeout(this.reconnects.get(id));
    this.reconnects.delete(id);
    this.recentDisconnects.delete(id);
    const c = this.clients.get(id);
    this.clients.delete(id);
    c?.quit("Disconnect");
    const s = this.state(id);
    s.status = "disconnected";
    s.identified = false;
    s.connectedAt = undefined;
    s.nickSince = undefined;
    this.listPending.delete(id);
    this.verifySubmitted.delete(id);
    this.updateSession(id, false);
    for (const b of s.buffers) {
      b.joined = false;
      b.users = [];
    }
    this.push("network_state", s);
  }
  close() {
    this.flushSession();
    this.closing = true;
    for (const id of [...this.clients.keys(), ...this.reconnects.keys()])
      this.disconnect(id);
  }
  reset() {
    clearTimeout(this.saveTimer);
    this.saveTimer = undefined;
    for (const timer of this.reconnects.values()) clearTimeout(timer);
    this.reconnects.clear();
    this.recentDisconnects.clear();
    for (const timer of this.pruneTimers.values()) clearTimeout(timer);
    this.pruneTimers.clear();
    for (const p of this.pendingAutoJoins.values()) if (p.timer) clearTimeout(p.timer);
    this.pendingAutoJoins.clear();
    for (const [id, c] of this.clients) {
      if (c.connection) {
        c.connection.auto_reconnect = false;
        c.connection.requested_disconnect = true;
      }
      try {
        c.quit("Reset");
      } catch {
        /* ignore */
      }
      this.clients.delete(id);
    }
    this.userlists.clear();
    this.listPending.clear();
    this.verifySubmitted.clear();
    this.recentlyCompletedBots.clear();
    this.debugOverlay.clear();
    this.states.clear();
    this.session.clear();
    try {
      rmSync(join(this.configDir, "session.yml"), { force: true });
    } catch {
      /* ignore */
    }
  }
  connect(id: string) {
    if (this.clients.has(id)) return;
    clearTimeout(this.reconnects.get(id));
    this.reconnects.delete(id);
    const n = this.db.network(id),
      s = this.state(id),
      c = new Client();
    this.clients.set(id, c);
    const status = (state: NetworkState["status"]) => {
      s.status = state;
      this.push("network_state", s);
    };
    s.identified = false;
    let awaitingVerification = false;
    let haltReconnect = false;
    let nickFallbacks = 0;
    const markIdentified = (force = false) => {
      if (awaitingVerification && !force) return;
      awaitingVerification = false;
      this.verifySubmitted.delete(id);
      this.alerts.resolveMatching(a => a.networkId === id && a.category === "nickserv", "Identified with NickServ");
      if (!s.identified) {
        s.identified = true;
        status(s.status);
      }
      this.flushAutoJoins(id);
    };
    const log = (msg: string, type: Message["type"] = "system") =>
      this.log(id, STATUS, type, "", msg);
    const on = (name: string, fn: (event: any) => void) =>
      c.on(name, (event: any) => {
        if (this.clients.get(id) !== c) return;
        try {
          fn(event);
        } catch (e) {
          log(String(e), "error");
        }
      });
    status("connecting");
    on("reconnecting", () => status("reconnecting"));
    const network = { networkId: id, networkName: n.name };
    const stopAutoReconnect = (reason: string) => {
      if (haltReconnect) return;
      haltReconnect = true;
      clearTimeout(this.reconnects.get(id));
      this.reconnects.delete(id);
      if (c.connection) {
        c.connection.auto_reconnect = false;
        c.connection.requested_disconnect = true;
      }
      this.clients.delete(id);
      this.clearNetworkPrunes(id);
      this.clearAutoJoins(id);
      this.listPending.delete(id);
      s.identified = false;
      s.connectedAt = undefined;
      s.nickSince = undefined;
      awaitingVerification = false;
      for (const b of s.buffers) {
        b.joined = false;
        b.users = [];
      }
      status("disconnected");
      this.updateSession(id, false);
      this.flushSession();
      log(
        `Auto-reconnect paused to avoid triggering a ban (${reason}). Reconnect manually when ready.`,
        "error",
      );
      this.alerts.raise({
        ...network,
        key: `conn:${id}`,
        category: "connection",
        title: "Auto-reconnect paused (flood / ban)",
        message: `${reason} — Auto-reconnect paused to avoid hammering the server. Click Connect when ready.`,
      });
      try {
        c.connection?.end();
      } catch {
        /* ignore */
      }
    };
    const connectionError = (event: any) => {
      if (haltReconnect) return;
      const err = event?.error ?? event;
      const code = err?.code || event?.code || "";
      const detail = err?.message || event?.message || code || String(err);
      if (BAN_OR_FLOOD_RE.test(detail)) {
        stopAutoReconnect(detail);
        return;
      }
      const cert = /SELF_SIGNED|CERT_|UNABLE_TO_VERIFY|UNABLE_TO_GET_ISSUER|certificate/i.test(
        code + " " + detail,
      );
      const message = cert
        ? `TLS error (${detail}) — enable "Accept self-signed certificates" in network settings if you trust this server.`
        : `Connection closed: ${detail}`;
      log(message, "error");
      this.alerts.raise({
        ...network,
        key: `conn:${id}`,
        category: "connection",
        title: cert ? "TLS certificate error" : "Connection failed",
        message,
        delayMs: cert ? 0 : 4000,
      });
    };
    on("socket close", (err) => {
      if (haltReconnect) return;
      if (err) connectionError(err);
      if (haltReconnect) return;
      const now = Date.now();
      const recent = (this.recentDisconnects.get(id) ?? []).filter((t) => now - t < 120_000);
      recent.push(now);
      this.recentDisconnects.set(id, recent);
      if (recent.length >= 4) {
        this.recentDisconnects.delete(id);
        stopAutoReconnect("Repeated disconnect/reconnect loop detected (4 disconnects in 2 minutes)");
        return;
      }
      this.clearNetworkPrunes(id);
      this.clearAutoJoins(id);
      this.listPending.delete(id);
      s.identified = false;
      s.connectedAt = undefined;
      s.nickSince = undefined;
      awaitingVerification = false;
      for (const b of s.buffers) {
        b.joined = false;
        b.users = [];
      }
      status("reconnecting");
    });
    // The framework retries established connections only. Retry failed initial connections too.
    on("close", () => {
      if (haltReconnect) return;
      this.clients.delete(id);
      status("reconnecting");
      this.reconnects.set(
        id,
        setTimeout(() => this.connect(id), 30000),
      );
    });
    for (const event of ["socket error", "error"]) on(event, connectionError);

    // irc-framework translates some numerics into named events.
    const codes: Record<string, string> = {
      password_mismatch: "464",
      channel_is_full: "471",
      invite_only_channel: "473",
      banned_from_channel: "474",
      bad_channel_key: "475",
    };
    const ircError = (cmd: string, target: string, reason: string) => {
      const message = [target, reason].filter(Boolean).join(": ") || `IRC error ${cmd}`;
      log(`[${cmd}] ${message}`, "error");
      if (cmd === "451" && s.status !== "connected") return;
      const wait = parseWaitDurationSeconds(message);
      if (this.listPending.has(id) && (wait || cmd === "263")) {
        this.listPending.delete(id);
        const now = Date.now();
        const secs = wait?.seconds ?? 15;
        const retryAt =
          wait?.kind === "connect" && s.connectedAt
            ? Math.max(now + 2000, s.connectedAt + (secs + 1) * 1000)
            : now + (secs + 1) * 1000;
        this.push("channel_list", {
          networkId: id,
          status: "cooldown",
          channels: [],
          message,
          retryAt,
        });
        return;
      }
      if (cmd === "477") {
        const pending = this.pendingAutoJoins.get(id);
        if (pending) {
          if (channel(target)) pending.channels.add(target);
          return;
        }
        this.push("nickserv_prompt", { networkId: id, channel: target, reason: reason || message });
      }
      if (cmd === "474" && channel(target)) {
        const b = this.buffer(id, target);
        b.joined = false;
        b.users = [];
        this.updateSession(id, s.status === "connected", target, false);
        this.flushSession();
        this.publish(id, b);
      }
      const join = ["471", "473", "474", "475", "477"].includes(cmd);
      const nick = ["432", "433", "436"].includes(cmd);
      if (!join && !nick && !channel(target) && (cmd === "465" || BAN_OR_FLOOD_RE.test(message))) {
        stopAutoReconnect(message);
        return;
      }
      const title =
        cmd === "464"
          ? "Wrong server password"
          : nick
            ? "Nick error"
            : cmd === "477"
              ? "Registration required"
              : join
                ? "Cannot join channel"
                : "IRC error";
      this.alerts.raise({
        ...network,
        target,
        title,
        message,
        category: join ? "channel" : nick || cmd === "464" ? "connection" : "system",
        key: join
          ? `chan:${id}:${target.toLowerCase()}`
          : `irc:${id}:${cmd}:${target.toLowerCase()}`,
        delayMs: cmd === "477" ? 3000 : 0,
      });
    };
    on("irc error", (e) => {
      const cmd = String(e.command || e.code || codes[e.error] || e.error || "IRC");
      ircError(
        cmd,
        e.channel || e.nick || "",
        e.reason ||
          e.message ||
          (cmd === "464" ? "Server rejected the password" : e.error || String(e)),
      );
    });
    on("unknown command", (e) => {
      const cmd = String(e.command || "");
      if (!/^[45]\d\d$/.test(cmd)) return;
      const parts = Array.isArray(e.params) ? e.params.slice(1).filter(Boolean) : [];
      const target = parts.length > 1 || channel(parts[0]) ? parts.shift() : "";
      ircError(cmd, target, parts.join(": "));
    });
    on("nick invalid", (e) => {
      const reason = String(e.reason || "Invalid nickname");
      ircError("432", e.nick, reason);
      if (s.status !== "connected") {
        if (BAN_OR_FLOOD_RE.test(reason)) {
          stopAutoReconnect([e.nick, reason].filter(Boolean).join(": "));
          return;
        }
        const hasAlt = Boolean(n.altNick && !eq(e.nick || "", n.altNick));
        if (nickFallbacks < 2) {
          nickFallbacks++;
          const base = (e.nick || n.nick || "user").replace(/[^A-Za-z0-9_-]/g, "").slice(0, 12) || "user";
          const nextNick =
            hasAlt && nickFallbacks === 1
              ? n.altNick
              : `${base}${Math.floor(10 + Math.random() * 90)}`;
          c.changeNick(nextNick);
          return;
        }
      }
    });
    on("nick in use", (e) => {
      ircError("433", e.nick, e.reason);
      c.changeNick(n.altNick && e.nick !== n.altNick ? n.altNick : e.nick + "_");
    });
    on("registered", (e) => {
      nickFallbacks = 0;
      this.alerts.resolveMatching(
        (a) => a.networkId === id && a.category === "connection",
        "Connected",
      );
      s.nick = e?.nick || c.user.nick;
      s.connectedAt = Date.now();
      s.nickSince = s.connectedAt;
      status("connected");
      this.updateSession(id, true);
      const current = this.db.network(id);
      for (const cmd of current.performCommands) {
        if (s.identified && /\b(?:nickserv|ns)\b.*\bidentify\b/i.test(cmd)) continue;
        cmd.startsWith("/") ? this.send(id, STATUS, cmd) : c.raw(cmd);
      }
      const joinTargets = uniqueChannels([
        ...current.autoJoin,
        ...(this.session.get(id)?.channels ?? []),
        ...this.queue.items
          .filter((t) => t.networkId === id && t.status === "queued")
          .map((t) => t.channel),
      ]).filter(channel);
      const waitsForIdentify =
        !s.identified &&
        current.performCommands.some((cmd) =>
          /\b(?:nickserv|ns)\b.*\bidentify\b/i.test(cmd),
        );
      if (waitsForIdentify && joinTargets.length) {
        this.deferAutoJoins(id, joinTargets);
      } else {
        for (const target of joinTargets) c.join(target);
      }
      this.queue.tick();
    });
    on("whois", (e) => log(JSON.stringify(e)));
    on("topic", (e) => {
      this.buffer(id, e.channel).topic = e.topic;
      this.log(id, e.channel, "topic", e.nick || "", e.topic);
    });
    const users = (b: BufferState) =>
      this.push("users_update", {
        networkId: id,
        target: b.target,
        users: b.users,
      });
    on("userlist", (e) => {
      const b = this.buffer(id, e.channel);
      b.users = e.users.map(({ nick, modes }: User) => ({
        nick,
        modes,
        prefix: modes.includes("o")
          ? "@"
          : modes.includes("h")
            ? "%"
            : modes.includes("v")
              ? "+"
              : "",
      }));
      this.userlists.add(`${id}\n${b.target.toLowerCase()}`);
      for (const u of b.users) this.cancelBotPrune(id, u.nick, b.target);
      for (const bot of this.db.channelBots(id, b.target)) {
        if (!b.users.some((u) => eq(u.nick, bot)))
          this.scheduleBotPrune(id, bot, b.target);
      }
      users(b);
    });
    on("loggedin", () => markIdentified());
    on("loggedout", () => {
      s.identified = false;
      status(s.status);
    });
    on("mode", (e) => {
      if (channel(e.target)) {
        c.raw("NAMES", e.target);
      } else if (e.target && eq(e.target, s.nick) && Array.isArray(e.modes)) {
        for (const m of e.modes) {
          if (m?.mode === "+r") {
            markIdentified();
          } else if (m?.mode === "-r") {
            s.identified = false;
            status(s.status);
          }
        }
      }
    });
    for (const type of ["join", "part", "kick"] as const)
      on(type, (e) => {
        const b = this.buffer(id, e.channel),
          nick = e.kicked || e.nick;
        b.users = b.users.filter((u) => !eq(u.nick, nick));
        if (type === "join") b.users.push({ nick, modes: [], prefix: "" });
        if (eq(nick, s.nick)) {
          b.joined = type === "join";
          if (b.joined) this.alerts.resolveByKey(`chan:${id}:${e.channel.toLowerCase()}`, `Joined ${e.channel}`);
          this.updateSession(id, true, b.target, b.joined);
          if (!b.joined) {
            b.users = [];
            this.userlists.delete(`${id}\n${b.target.toLowerCase()}`);
          }
        } else if (type === "join") {
          this.cancelBotPrune(id, nick, b.target);
        } else {
          this.scheduleBotPrune(id, nick, b.target);
        }
        this.log(
          id,
          b.target,
          type === "kick" ? "part" : type,
          nick,
          e.message || type,
        );
        users(b);
        this.queue.tick();
      });
    for (const type of ["quit", "nick"] as const)
      on(type, (e) => {
        if (type === "nick" && eq(e.nick, s.nick)) {
          s.nick = e.new_nick;
          s.nickSince = Date.now();
          s.identified = false;
          awaitingVerification = false;
          status(s.status);
        }
        if (type === "quit" && !eq(e.nick, s.nick)) {
          this.scheduleBotPrune(id, e.nick);
        } else if (type === "nick" && !eq(e.nick, s.nick)) {
          this.cancelBotPrune(id, e.new_nick);
          this.scheduleBotPrune(id, e.nick);
        }
        for (const b of s.buffers) {
          const u = b.users.find((u) => eq(u.nick, e.nick));
          if (!u) continue;
          if (type === "quit") b.users = b.users.filter((x) => x !== u);
          else u.nick = e.new_nick;
          users(b);
          this.log(id, b.target, type, e.nick, e.new_nick || e.message || type);
        }
      });
    for (const type of [
      "privmsg",
      "notice",
      "action",
      "ctcp request",
      "ctcp response",
    ] as const)
      on(type, (e) => {
        // Our outgoing NickServ messages were already logged locally.
        if (e.nick && eq(e.nick, s.nick) && eq(e.target, "NickServ")) return;
        const target = channel(e.target)
          ? e.target
          : type === "notice" && eq(e.nick || "", "Global")
            ? STATUS
            : e.nick || STATUS;
        // Trailing bot completion notices (e.g. "** Transfer Completed ...") should not reopen an auto-closed XDCC bot PM.
        if (type === "notice" && target !== STATUS && !channel(target)) {
          const graceKey = `${id}\n${target.toLowerCase()}`;
          const until = this.recentlyCompletedBots.get(graceKey);
          if (until) {
            if (until > Date.now() && !s.buffers.some((b) => eq(b.target, target))) {
              this.db.message({
                networkId: id,
                target,
                type: "notice",
                fromNick: e.nick || "",
                text: String(e.message || ""),
                isMention: false,
                detectedPacks: [],
                timestamp: Date.now(),
              });
              return;
            }
            if (until <= Date.now()) this.recentlyCompletedBots.delete(graceKey);
          }
        }
        this.log(
          id,
          target,
          type === "ctcp request" || type === "ctcp response" ? "ctcp" : type,
          e.nick || "",
          e.message,
        );
        if (type === "notice" && target === STATUS && this.listPending.has(id)) {
          const wait = parseWaitDurationSeconds(String(e.message || ""));
          if (wait) {
            this.listPending.delete(id);
            const now = Date.now();
            const retryAt =
              wait.kind === "connect" && s.connectedAt
                ? Math.max(now + 2000, s.connectedAt + (wait.seconds + 1) * 1000)
                : now + (wait.seconds + 1) * 1000;
            this.push("channel_list", {
              networkId: id,
              status: "cooldown",
              channels: [],
              message: String(e.message || ""),
              retryAt,
            });
          }
        }
        if (e.nick && eq(e.target, s.nick)) {
          if (eq(e.nick, "NickServ") && (type === "notice" || type === "privmsg")) {
            const plain = String(e.message || "").replace(/\x03\d{0,2}(?:,\d{1,2})?|[\x00-\x1f]/g, "");
            if (/\b(?:password (?:is )?(?:incorrect|invalid|wrong)|(?:incorrect|invalid|wrong) password|authentication failed)\b/i.test(plain)) {
              this.alerts.raise({ ...network, key: `nickserv:${id}`, category: "nickserv",
                title: "Wrong NickServ password", message: "NickServ authentication failed." });
            }
            if (
              /\b(?:activation instructions|complete registration|not confirmed|not (?:yet )?verified|to confirm (?:it|your)|to verify (?:it|your)|if not confirmed|confirmation code|verification code|emailed to you|check your email)\b/i.test(plain)
            ) {
              awaitingVerification = true;
              if (s.identified) {
                s.identified = false;
                status(s.status);
              }
            } else if (
              /\b(?:no longer logged in|please choose a different nickname|this nickname is registered|is registered and protected|not registered)\b/i.test(plain)
            ) {
              awaitingVerification = false;
              if (s.identified) {
                s.identified = false;
                status(s.status);
              }
            } else if (
              /\b(?:you are now identified|you are already identified|password accepted|you are now logged in|now recognized|registered under your account|(?:has (?:now )?been|is now|successfully) (?:confirmed|verified)|confirmation successful|thank you for verifying)\b/i.test(plain)
            ) {
              markIdentified(true);
            } else if (
              (/\bis now registered\b/i.test(plain) ||
                /^nickname\s+\S+\s+(?:has been |is now )?registered\b/i.test(plain)) &&
              !/\b(?:verify|confirm|activation|check your email|code)\b/i.test(plain)
            ) {
              markIdentified(this.verifySubmitted.has(id));
            }
          }
          if (
            (type === "ctcp request" || type === "ctcp response") &&
            /^DCC (S?SEND|ACCEPT) /i.test(e.message)
          )
            this.queue.handleDcc(id, e.nick, e.message);
          else if (type === "notice" || type === "privmsg")
            this.queue.notice(id, e.nick, e.message);
        }
      });
    let listItems: { channel: string; users: number; topic: string }[] = [];
    on("channel list start", () => {
      listItems = [];
      this.push("channel_list", { networkId: id, status: "loading", channels: [] });
    });
    on("channel list", (batch: any[]) => {
      for (const ch of batch || []) {
        const name = String(ch?.channel || "");
        if (!/^[#&+!]/.test(name) || listItems.length >= 5000) continue;
        listItems.push({
          channel: name,
          users: Number(ch.num_users) || 0,
          topic: String(ch.topic || ""),
        });
      }
    });
    on("channel list end", () => {
      this.listPending.delete(id);
      listItems.sort((a, b) => b.users - a.users || a.channel.localeCompare(b.channel));
      this.push("channel_list", { networkId: id, status: "done", channels: listItems });
    });
    const saslAccount = n.saslEnabled
      ? n.saslUseNickServ
        ? n.nick
        : n.saslUsername
      : "";
    const saslPassword = n.saslEnabled
      ? n.saslUseNickServ
        ? this.db.settings.defaultNickServPassword
        : n.saslPassword
      : "";
    c.connect({
      host: n.host,
      port: n.port,
      tls: n.tls,
      rejectUnauthorized: n.rejectUnauthorized,
      nick: n.nick,
      username: n.username,
      gecos: n.realname,
      password: n.password,
      version: this.db.settings.ctcpVersion.trim() || DEFAULT_CTCP_VERSION,
      account:
        saslAccount && saslPassword
          ? { account: saslAccount, password: saslPassword }
          : undefined,
      auto_reconnect_max_retries: Infinity,
    });
  }
  join(id: string, target: string) {
    if (!this.ready(id, target)) this.clients.get(id)?.join(atom.parse(target));
  }
  say(id: string, bot: string, text: string) {
    this.clients.get(id).say(atom.parse(bot), line.parse(text));
  }
  ctcp(id: string, bot: string, text: string) {
    this.clients.get(id).ctcpRequest(bot, "DCC", line.parse(text).slice(4));
  }
  nickServ(id: string, request: NickServRequest, password: string) {
    const { status, nick } = this.state(id);
    if (status !== "connected") throw Error("Network disconnected");
    let command: string;
    let masked: string;
    if (request.action === "verify") {
      const raw = request.rawCommand?.trim().replace(/^\/msg\s+NickServ\s+/i, "");
      const code = request.code?.trim();
      if (!raw && !code) throw Error("Enter a verification code or command");
      command = raw || `VERIFY REGISTER ${nick} ${code}`;
      masked = "VERIFY ********";
      this.verifySubmitted.add(id);
    } else {
      if (request.action === "register") this.verifySubmitted.delete(id);
      if (!password) throw Error("Enter a NickServ password or use a saved password");
      const verb = request.action.toUpperCase();
      const email = request.action === "register" && request.email?.trim();
      const suffix = email ? " " + email : "";
      command = `${verb} ${password}${suffix}`;
      masked = `${verb} ********${suffix}`;
    }
    this.say(id, "NickServ", command);
    this.log(id, "NickServ", "privmsg", nick, masked);
  }
  send(id: string, target: string, text: string) {
    line.parse(text);
    atom.parse(target);
    const s = this.state(id),
      c = this.clients.get(id);
    const [verb, ...args] = text.startsWith("/")
      ? text.slice(1).split(/ +/)
      : ["say", text];
    const cmd = verb.toLowerCase(),
      first = args[0],
      rest = args.slice(1).join(" "),
      body = args.join(" ");
    if (cmd === "clear") {
      this.db.sql
        .prepare("DELETE FROM messages WHERE networkId=? AND target=?")
        .run(id, target);
      this.read(id, target);
      this.push("cleared", { networkId: id, target });
      return;
    }
    if (cmd === "query") {
      this.publish(id, this.buffer(id, atom.parse(first)));
      if (!rest) return;
    }
    if (cmd === "xdcc") {
      this.queue.enqueue(
        id,
        channel(target) ? target : "",
        first,
        Number(rest.replace(/^#/, "")),
      );
      return;
    }
    if (!c || s.status !== "connected") throw Error("Network disconnected");
    switch (cmd) {
      case "join":
        return void c.join(atom.parse(first), args[1]);
      case "part": {
        const name = channel(first) ? first : target;
        c.part(name, channel(first) ? rest : body);
        if (channel(name)) {
          const b = this.buffer(id, name);
          b.joined = false;
          this.updateSession(id, true, name, false);
          this.publish(id, b);
        }
        return;
      }
      case "nick":
        return void c.changeNick(atom.parse(first));
      case "whois":
        return void c.raw("WHOIS", atom.parse(first));
      case "list":
        this.listPending.add(id);
        this.push("channel_list", { networkId: id, status: "loading", channels: [] });
        return void (args.length ? c.list(...args) : c.list());
      case "raw":
        return void c.raw(body);
      case "topic":
        return void c.raw(
          "TOPIC " +
            (channel(first) ? first : target) +
            ((channel(first) ? rest : body)
              ? " :" + (channel(first) ? rest : body)
              : ""),
        );
      case "kick":
        return void c.raw(
          "KICK " +
            (channel(first) ? first + " " + args[1] : target + " " + first) +
            " :" +
            (channel(first) ? args.slice(2).join(" ") : rest),
        );
      case "mode":
        return void c.raw(
          "MODE " + (/^[+-]/.test(first) ? target + " " : "") + body,
        );
      case "me":
        c.action(target, body);
        this.log(id, target, "action", s.nick, body);
        break;
      case "notice":
        c.notice(atom.parse(first), rest);
        this.log(id, first, "notice", s.nick, rest);
        break;
      case "msg":
      case "query":
        if (eq(first, "NickServ") && /^\s*(?:verify|confirm)\s+/i.test(rest))
          this.verifySubmitted.add(id);
        this.say(id, first, rest);
        this.log(id, first, "privmsg", s.nick, rest);
        break;
      case "say":
        if (eq(target, "NickServ") && /^\s*(?:verify|confirm)\s+/i.test(body))
          this.verifySubmitted.add(id);
        this.say(id, target, body);
        this.log(id, target, "privmsg", s.nick, body);
        break;
      default:
        throw Error("Unknown command");
    }
  }
}
