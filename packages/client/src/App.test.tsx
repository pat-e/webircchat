// @vitest-environment happy-dom
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import type { Message, State } from "@webircchat/shared";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const buf = (target: string, extra = {}) => ({ target, topic: "", users: [], unread: 0, mentions: 0, joined: true, ...extra });
const state: State = {
  networks: [
    { id: "n1", name: "Rizon", host: "irc.rizon.net", port: 6697, tls: true, rejectUnauthorized: true, nick: "me", altNick: "", username: "u", realname: "r", saslUsername: "", autoJoin: [], autoConnect: true, createdAt: 1 },
  ],
  states: [
    {
      networkId: "n1",
      status: "connected",
      nick: "me",
      buffers: [
        buf("*status", { joined: false }),
        buf("#chat", {
          topic: "\x02Welcome\x02 to #chat",
          unread: 2,
          mentions: 1,
          users: [
            { nick: "alice", modes: ["o"], prefix: "@" },
            { nick: "bob", modes: [], prefix: "" },
          ],
        }),
      ],
    },
  ],
  transfers: [
    {
      id: "t1", networkId: "n1", channel: "#chat", bot: "Bot", packNumber: 7, filename: "file.bin", totalBytes: 1000, receivedBytes: 500, status: "downloading", mode: "active",
      queuePosition: null, statusMessage: "", error: null, localPath: null, incompletePath: null, speedBps: 2 * 1024 * 1024, etaSeconds: 30, retries: 0, createdAt: 1, updatedAt: 1, completedAt: null,
    },
  ],
  offers: [],
  settings: { maxConcurrentDownloads: 2, maxPerBot: 1, autoAcceptPolicy: "requested_only", speedLimitKBps: 0, passiveDccEnabled: false, passivePortMin: 50000, passivePortMax: 50020, publicIp: "", retryCount: 3, requestTimeoutSec: 90 },
};
const msg = (id: number, over: Partial<Message>): Message => ({ id, networkId: "n1", target: "#chat", type: "privmsg", fromNick: "alice", text: "", timestamp: 1_700_000_000_000 + id * 1000, isMention: false, detectedPacks: [], ...over });
const history: Message[] = [
  msg(1, { text: "hello \x0304red\x03 https://example.com/x." }),
  msg(2, { text: "#12 [1.4G] Some.File.mkv", detectedPacks: [{ bot: "alice", packNumber: 12, size: "1.4G", filename: "Some.File.mkv" }] }),
  msg(3, { type: "join", fromNick: "carol", text: "join" }),
];

class FakeWS {
  static last: FakeWS | null = null;
  readyState = 0;
  onopen: (() => void) | null = null;
  onmessage: ((e: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  constructor(public url: string) {
    FakeWS.last = this;
    setTimeout(() => {
      this.readyState = 1;
      this.onopen?.();
    }, 0);
  }
  send() {}
  close() {
    this.readyState = 3;
  }
}

let root: Root;
let host: HTMLElement;
const calls: string[] = [];
beforeEach(() => {
  calls.length = 0;
  host = document.createElement("div");
  document.body.appendChild(host);
  vi.stubGlobal("WebSocket", FakeWS);
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      calls.push(`${init?.method ?? "GET"} ${url}`);
      const body = url.includes("/messages") ? history : url.includes("/state") ? state : url.includes("/config") ? { basePath: "" } : {};
      return new Response(JSON.stringify(body), { status: 200 });
    }),
  );
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});
const flush = () => act(async () => void (await new Promise((r) => setTimeout(r, 20))));

it("renders chat, formatting, pack buttons, transfer bar and the other views", async () => {
  const { App } = await import("./App");
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await flush();
  const text = () => host.textContent ?? "";
  expect(text()).toContain("webircchat");
  expect(text()).toContain("Rizon");
  expect(text()).toContain("hello");
  expect(text()).toContain("Queue #12");
  expect(text()).toContain("carol joined");
  expect(text()).toContain("alice"); // user list
  const link = host.querySelector("a[href='https://example.com/x']") as HTMLAnchorElement;
  expect(link.rel).toBe("noopener noreferrer");
  expect(link.target).toBe("_blank");
  const red = [...host.querySelectorAll("span")].find((s) => s.textContent === "red" && (s as HTMLElement).style.color);
  expect(red).toBeTruthy();
  expect(calls.some((c) => c === "GET ./api/state" || c.endsWith("/api/state"))).toBe(true);
  expect(FakeWS.last?.url).toMatch(/^ws:\/\/[^/]+\/ws$/);
  // transfer bar visible
  expect(text()).toContain("file.bin");
  expect(text()).toContain("2.00 MB/s");

  // queue pack from chat
  const queue = [...host.querySelectorAll("button")].find((b) => b.textContent?.includes("Queue #12"))!;
  await act(async () => queue.click());
  await flush();
  expect(calls).toContain("POST /api/xdcc/transfers");

  for (const [tab, expected] of [
    ["Downloads", "Quick import"],
    ["XDCC Search", "Find packs"],
    ["Settings", "Max concurrent downloads"],
  ] as const) {
    const nav = [...host.querySelectorAll("nav button")].find((b) => b.textContent?.includes(tab))!;
    await act(async () => nav.click());
    await flush();
    expect(text()).toContain(expected);
  }
});
