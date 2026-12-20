import {
  STATUS,
  parsePackAnnouncements,
  type Message,
  type NetworkState,
  type BufferState,
  type Push,
  type User,
} from "@webircchat/shared";
import { DB } from "../db";
import { atom, line } from "../config";
import type { XdccQueueManager } from "../xdcc/XdccQueueManager";
const { Client } = require("irc-framework");
const eq = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();
const channel = (name: string) => /^[#&]/.test(name);
export class IrcManager {
  queue!: XdccQueueManager;
  states = new Map<string, NetworkState>();
  private clients = new Map<string, any>();
  private reconnects = new Map<string, NodeJS.Timeout>();
  constructor(
    private db: DB,
    private push: Push,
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
    let b = s.buffers.find((b) => eq(b.target, target));
    if (!b) {
      b = {
        target,
        topic: "",
        joined: false,
        users: [],
        mentions: 0,
        unread: 0,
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
    b.unread = b.mentions = 0;
    this.publish(id, b);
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
    const incoming =
      !eq(fromNick, s.nick) && ["privmsg", "notice", "action"].includes(type);
    const isMention =
      incoming &&
      ((target !== STATUS && !channel(target)) ||
        text.toLowerCase().includes(s.nick.toLowerCase()));
    if (incoming) b.unread++;
    if (isMention) b.mentions++;
    const detectedPacks =
      channel(target) && incoming ? parsePackAnnouncements(text, fromNick) : [];
    this.push(
      "message",
      this.db.message({
        networkId,
        target: b.target,
        type,
        fromNick,
        text,
        isMention,
        detectedPacks,
        timestamp: Date.now(),
      }),
    );
    this.publish(networkId, b);
  }
  disconnect(id: string) {
    clearTimeout(this.reconnects.get(id));
    this.reconnects.delete(id);
    const c = this.clients.get(id);
    this.clients.delete(id);
    c?.quit("Disconnect");
    const s = this.state(id);
    s.status = "disconnected";
    for (const b of s.buffers) {
      b.joined = false;
      b.users = [];
    }
    this.push("network_state", s);
  }
  close() {
    for (const id of [...this.clients.keys(), ...this.reconnects.keys()])
      this.disconnect(id);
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
    on("socket close", () => {
      for (const b of s.buffers) {
        b.joined = false;
        b.users = [];
      }
      status("reconnecting");
    });
    // The framework retries established connections only. Retry failed initial connections too.
    on("close", () => {
      this.clients.delete(id);
      status("reconnecting");
      this.reconnects.set(
        id,
        setTimeout(() => this.connect(id), 30000),
      );
    });
    for (const event of ["socket error", "irc error", "error"])
      on(event, (e) => log(e?.error || e?.message || String(e), "error"));
    on("nick in use", (e) =>
      c.changeNick(
        n.altNick && e.nick !== n.altNick ? n.altNick : e.nick + "_",
      ),
    );
    on("registered", () => {
      s.nick = c.user.nick;
      status("connected");
      for (const cmd of n.performCommands)
        cmd.startsWith("/") ? this.send(id, STATUS, cmd) : c.raw(cmd);
      for (const target of new Set([
        ...this.db.network(id).autoJoin,
        ...this.queue.items
          .filter((t) => t.networkId === id && t.status === "queued")
          .map((t) => t.channel),
      ]))
        if (channel(target)) c.join(target);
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
      users(b);
    });
    on("mode", (e) => {
      if (channel(e.target)) c.raw("NAMES", e.target);
    });
    for (const type of ["join", "part", "kick"] as const)
      on(type, (e) => {
        const b = this.buffer(id, e.channel),
          nick = e.kicked || e.nick;
        b.users = b.users.filter((u) => !eq(u.nick, nick));
        if (type === "join") b.users.push({ nick, modes: [], prefix: "" });
        if (eq(nick, s.nick)) {
          b.joined = type === "join";
          if (!b.joined) b.users = [];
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
          status(s.status);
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
        const target = channel(e.target) ? e.target : e.nick || STATUS;
        this.log(
          id,
          target,
          type === "ctcp request" || type === "ctcp response" ? "ctcp" : type,
          e.nick || "",
          e.message,
        );
        if (e.nick && eq(e.target, s.nick)) {
          if (
            (type === "ctcp request" || type === "ctcp response") &&
            /^DCC (SEND|ACCEPT) /i.test(e.message)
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
        if (!ch?.channel || listItems.length >= 5000) continue;
        listItems.push({
          channel: String(ch.channel),
          users: Number(ch.num_users) || 0,
          topic: String(ch.topic || ""),
        });
      }
    });
    on("channel list end", () => {
      listItems.sort((a, b) => b.users - a.users || a.channel.localeCompare(b.channel));
      this.push("channel_list", { networkId: id, status: "done", channels: listItems });
    });
    c.connect({
      host: n.host,
      port: n.port,
      tls: n.tls,
      rejectUnauthorized: n.rejectUnauthorized,
      nick: n.nick,
      username: n.username,
      gecos: n.realname,
      password: n.password,
      account: n.saslUsername
        ? { account: n.saslUsername, password: n.saslPassword }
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
      case "part":
        return void c.part(
          channel(first) ? first : target,
          channel(first) ? rest : body,
        );
      case "nick":
        return void c.changeNick(atom.parse(first));
      case "whois":
        return void c.raw("WHOIS", atom.parse(first));
      case "list":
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
        this.say(id, first, rest);
        this.log(id, first, "privmsg", s.nick, rest);
        break;
      case "say":
        this.say(id, target, body);
        this.log(id, target, "privmsg", s.nick, body);
        break;
      default:
        throw Error("Unknown command");
    }
  }
}
