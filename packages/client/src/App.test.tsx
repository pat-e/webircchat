// @vitest-environment happy-dom
import { afterEach, beforeEach, expect, it, onTestFinished, vi } from "vitest";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import type { Message, State } from "@webircchat/shared";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const buf = (target: string, extra = {}) => ({ target, topic: "", users: [], unread: 0, mentions: 0, joined: true, ...extra });
const state: State = {
  networks: [
    { id: "n1", name: "Sample", host: "irc.example.net", port: 6697, tls: true, rejectUnauthorized: true, nick: "me", altNick: "", username: "u", realname: "r", saslUsername: "", autoJoin: [], autoConnect: true, createdAt: 1 },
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
  alerts: [],
  transfers: [
    {
      id: "t1", networkId: "n1", channel: "#chat", bot: "Bot", packNumber: 7, filename: "file.bin", totalBytes: 1000, receivedBytes: 500, status: "downloading", mode: "active", autoResume: false,
      queuePosition: null, statusMessage: "", error: null, localPath: null, incompletePath: null, speedBps: 2 * 1024 * 1024, etaSeconds: 30, retries: 0, createdAt: 1, updatedAt: 1, completedAt: null,
    },
  ],
  offers: [],
  settings: { maxConcurrentDownloads: 2, maxPerBot: 1, autoAcceptPolicy: "requested_only", speedLimitKBps: 0, autoExtract: false, deleteArchiveAfterExtract: false, autoCloseBotChats: true, preferSslDcc: false, passiveDccEnabled: false, passivePortMin: 50000, passivePortMax: 50020, publicIp: "", retryCount: 3, requestTimeoutSec: 90, defaultNick: "", defaultAltNick: "", defaultUsername: "me", defaultRealname: "WebIRC", ctcpVersion: "", defaultNickServEmail: "me@example.com", hasDefaultNickServPassword: true, debugShowPasswords: false, debugLogEnabled: false, chatlogAutoExportOnClear: true, chatlogExcludeAnnounces: true, chatlogArchivePruned: true, chatRetentionDays: 0, chatRetentionIncludeArchives: false, packSnapshotEnabled: true, packSnapshotTime: "04:10", packMaxAgeDays: 0 },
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
  onclose: ((e: { code: number }) => void) | null = null;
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
  localStorage.clear();
  host = document.createElement("div");
  document.body.appendChild(host);
  vi.stubGlobal("WebSocket", FakeWS);
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      calls.push(`${init?.method ?? "GET"} ${url}`);
      if (url.endsWith("/xdcc/check-duplicate")) return Response.json({ duplicate: false });
      const body = url.includes("/messages")
        ? history
        : url.includes("/state")
          ? state
          : url.includes("/extract-passwords")
            ? { content: "", count: 0, path: "/config/extract-passwords.txt" }
            : url.includes("/config")
              ? { basePath: "" }
              : {};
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
  expect(text()).toContain("Sample");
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
  expect(calls).toContain("POST /api/xdcc/check-duplicate");
  expect(host.textContent).not.toContain("Already downloaded");
  expect(calls).toContain("POST /api/xdcc/transfers");

  for (const [tab, expected] of [
    ["Downloads", "Quick import"],
    ["Search", "Find packs"],
    ["Alerts", "No active alerts."],
    ["Settings", "Max concurrent downloads"],
  ] as const) {
    const nav = [...host.querySelectorAll("nav button")].find((b) => b.textContent?.includes(tab))!;
    await act(async () => nav.click());
    await flush();
    expect(text()).toContain(expected);
  }
});

it("directs incoming offers to Downloads and waits for explicit approval", async () => {
  const { App } = await import("./App");
  const { handleEvent, setState } = await import("./lib/store");
  setState({ view: "chat" });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await flush();
  act(() => {
    handleEvent({ type: "settings_update", data: { ...state.settings, autoAcceptPolicy: "prompt" } });
    handleEvent({ type: "pending_offer", data: {
      id: "o1", networkId: "n1", bot: "Bot", filename: "pending.bin", port: 5000,
      ip: "127.0.0.1", totalBytes: 123, expiresAt: Date.now() + 90000,
    } });
  });
  expect(host.textContent).toContain("Review the incoming DCC offer in Downloads");
  const downloads = [...host.querySelectorAll("nav button")].find((b) => b.textContent?.includes("Downloads"))!;
  await act(async () => downloads.click());
  expect(host.textContent).toContain("pending.bin");
  expect(host.textContent).toContain("awaiting approval");
  expect(calls).not.toContain("POST /api/xdcc/offers/o1/accept");
  await click("Accept");
  expect(calls).toContain("POST /api/xdcc/offers/o1/accept");
  act(() => handleEvent({ type: "offer_removed", data: "o1" }));
  expect(host.textContent).not.toContain("pending.bin");
});

it("marks unencrypted DCC while waiting and downloading without counting fallback as a retry", async () => {
  const { App } = await import("./App");
  const { handleEvent } = await import("./lib/store");
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await flush();
  const downloads = [...host.querySelectorAll("nav button")].find((b) => b.textContent?.includes("Downloads"))!;
  await act(async () => downloads.click());
  const transfer = { ...state.transfers[0], plainFallback: true };
  act(() => handleEvent({ type: "transfer_update", data: { ...transfer, status: "waiting_bot", mode: null } }));
  expect(host.textContent).toContain("Unencrypted DCC");
  expect(host.textContent).not.toContain("retry 1");
  act(() => handleEvent({ type: "transfer_update", data: transfer }));
  expect(host.textContent).toContain("Active DCC (unencrypted)");
  act(() => handleEvent({ type: "transfer_update", data: state.transfers[0] }));
  expect(host.textContent).not.toContain("Active DCC (unencrypted)");
  act(() => handleEvent({ type: "settings_update", data: { ...state.settings, preferSslDcc: true } }));
  expect(host.textContent).toContain("Active DCC (unencrypted)");
});

it("shows queue and update times to the second while waiting and hides updates during download", async () => {
  const { App } = await import("./App");
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await flush();
  const downloads = [...host.querySelectorAll("nav button")].find((b) => b.textContent?.includes("Downloads"))!;
  await act(async () => downloads.click());
  const createdAt = new Date(2026, 0, 5, 12, 34, 56).getTime();
  const update = (status: string) => act(async () => {
    const data = { ...state.transfers[0], status, createdAt, updatedAt: createdAt + 1000 };
    FakeWS.last!.onmessage!({ data: JSON.stringify({ type: "transfer_update", data }) });
  });
  await update("waiting_bot");
  expect(host.textContent).toContain("Queued 2026-01-05 12:34:56");
  expect(host.textContent).toContain("Updated 2026-01-05 12:34:57");
  await update("downloading");
  expect(host.textContent).toContain("Queued 2026-01-05 12:34:56");
  expect(host.textContent).not.toContain("Updated 2026-01-05 12:34:57");
});

it("keeps Remove without a Download button on completed transfers", async () => {
  const { App } = await import("./App");
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await flush();
  const completed = { ...state.transfers[0], packNumber: 0, status: "completed", localPath: "/downloads/file.bin", completedAt: 2 };
  await act(async () => FakeWS.last!.onmessage!({ data: JSON.stringify({ type: "transfer_update", data: completed }) }));
  await click("Downloads");
  const row = host.querySelector('[title="/downloads/file.bin"]')!.closest("li")!;
  expect(row.textContent).toContain("Bot · direct DCC");
  expect(row.textContent).not.toContain("#0");
  expect(row.textContent).not.toContain("Download");
  const remove = row.querySelector<HTMLButtonElement>('button[aria-label="Remove"]')!;
  await act(async () => remove.click());
  expect(calls).toContain("DELETE /api/xdcc/transfers/t1");
});

const click = async (label: string) => {
  const button = [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === label)!;
  await act(async () => button.click());
};
const typeValue = (input: HTMLInputElement | HTMLTextAreaElement, value: string) => act(() => {
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input), "value")!.set!.call(input, value);
  input.dispatchEvent(new Event("input", { bubbles: true }));
});
const lastPayload = (path: string) => {
  const call = vi.mocked(fetch).mock.calls.filter(([url]) => String(url).endsWith(path)).at(-1);
  return JSON.parse(String(call?.[1]?.body));
};

const duplicate = { duplicate: true, filename: "Some.File.mkv", existingPath: "/downloads/Some.File.mkv" };

it("waits for confirmation before re-downloading a chat pack and lets Cancel abort", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  setState({ view: "chat" });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await flush();
  const queue = [...host.querySelectorAll("button")].find((b) => b.textContent?.includes("Queue #12"))!;
  for (const action of ["Cancel", "Re-download anyway"]) {
    vi.mocked(fetch).mockResolvedValueOnce(Response.json(duplicate));
    await act(async () => queue.click());
    const dialog = host.querySelector('[role="dialog"][aria-label="Already downloaded"]')!;
    expect(dialog.textContent).toContain(duplicate.existingPath);
    expect(calls).not.toContain("POST /api/xdcc/transfers");
    const button = [...dialog.querySelectorAll("button")].find((b) => b.textContent === action)!;
    await act(async () => button.click());
    expect(host.contains(dialog)).toBe(false);
    if (action === "Cancel") expect(calls).not.toContain("POST /api/xdcc/transfers");
  }
  expect(calls.filter((c) => c === "POST /api/xdcc/transfers")).toHaveLength(1);
});

it("shows live user counts behind joined channels in the sidebar", async () => {
  const { App } = await import("./App");
  const { handleEvent, setState } = await import("./lib/store");
  setState({ view: "chat", muted: {} });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const row = (name: string) => [...host.querySelectorAll('aside [role="button"]')].find((r) => r.textContent?.startsWith(name))!.textContent;
  const update = (target: string, nicks: string[]) => act(async () => handleEvent({ type: "users_update", data: { networkId: "n1", target, users: nicks.map((nick) => ({ nick, modes: [], prefix: "" })) } }));
  expect(row("chat")).toContain("chat(2)");
  expect(row("*status")).not.toContain("(");
  await update("#chat", ["alice", "bob", "carol"]);
  expect(row("chat")).toContain("chat(3)");
  // An empty list has not arrived yet, because the user is always in it.
  await update("#chat", []);
  expect(row("chat")).not.toContain("(");
});

it("checks the Search result before import and keeps queuing available if the check fails", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  const pack = { networkId: "n1", bot: "Bot", packNumber: 8, filename: duplicate.filename };
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation(async (url, init) => {
    if (String(url).includes("/xdcc/search")) {
      return Response.json({ results: [{ ...pack, source: "local", host: "irc.example.net", channel: "#packs" }] });
    }
    return original(url, init);
  });
  setState({ view: "search" });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  vi.mocked(fetch).mockResolvedValueOnce(Response.json(duplicate));
  await click("Queue");
  expect(lastPayload("/xdcc/check-duplicate")).toEqual(pack);
  expect(host.textContent).toContain("Already downloaded");
  await act(async () => { window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })); });
  expect(calls).not.toContain("POST /api/xdcc/import");
  vi.mocked(fetch).mockRejectedValueOnce(new Error("Check unavailable"));
  await click("Queue");
  expect(lastPayload("/xdcc/import")).toMatchObject({ text: "xdcc send #8", filename: duplicate.filename });
});

it("checks Quick Import as a batch and confirms all matching filenames together", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  setState({ view: "downloads" });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const text = "ircs://irc.example.net/chat\n/msg Bot xdcc batch #1-2";
  typeValue(host.querySelector("textarea")!, text);
  const requests = [1, 2].map((packNumber) => ({ bot: "Bot", packNumber }));
  vi.mocked(fetch).mockResolvedValueOnce(Response.json({ urls: [{ host: "irc.example.net", port: 6697, tls: true, channels: ["#chat"] }], requests }));
  await click("Parse");
  vi.mocked(fetch).mockResolvedValueOnce(Response.json([duplicate, { ...duplicate, filename: "other.zip", existingPath: "/downloads/other.zip" }]));
  await click("Queue All (2)");
  expect(lastPayload("/xdcc/check-duplicate")).toEqual({ items: requests.map((r) => ({ ...r, networkId: "n1" })) });
  const dialog = host.querySelector('[role="dialog"][aria-label="Already downloaded"]')!;
  expect(dialog.textContent).toContain("Some.File.mkv");
  expect(dialog.textContent).toContain("other.zip");
  expect(calls).not.toContain("POST /api/xdcc/import");
  await click("Re-download anyway");
  expect(lastPayload("/xdcc/import")).toEqual({ text });
});

it("opens the helper for a blocked join, uses saved credentials and shows replies live", async () => {
  const { App } = await import("./App");
  const { handleEvent, setState } = await import("./lib/store");
  setState({ view: "chat" });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  act(() => handleEvent({ type: "nickserv_prompt", data: { networkId: "n1", channel: "#locked", reason: "Registered nick required" } }));
  expect(host.textContent).toContain("Registered nick required");
  expect(host.querySelector('[role="dialog"]')).toBeNull();
  await click("Open NickServ Helper");
  const dialog = host.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("Connected as me");
  expect(dialog.querySelector('input[type="password"]')).toBeNull();
  expect(dialog.querySelector<HTMLInputElement>('input[type="email"]')!.value).toBe("me@example.com");
  await click("Send Register");
  expect(lastPayload("/nickserv")).toEqual({
    action: "register", useDefaultPassword: true, email: "me@example.com", savePerform: true, saveAsDefault: false,
  });
  act(() => handleEvent({ type: "message", data: msg(4, { target: "nickserv", fromNick: "NickServ", text: "Check your email" }) }));
  expect(dialog.querySelector('[role="log"]')?.textContent).toContain("Check your email");
  await click("Verify");
  typeValue(dialog.querySelector("input")!, "/msg NickServ VERIFY REGISTER me 1234");
  await click("Send Verification");
  expect(lastPayload("/nickserv")).toEqual({ action: "verify", rawCommand: "/msg NickServ VERIFY REGISTER me 1234" });
  await click("Retry /join #locked");
  expect(lastPayload("/send")).toEqual({ target: "*status", text: "/join #locked" });
  act(() => handleEvent({ type: "channel_update", data: { ...buf("#locked"), networkId: "n1" } }));
  expect(host.textContent).not.toContain("Open NickServ Helper");
  await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="NickServ Helper — Sample"]')!.click());
  await click("Identify");
  await click("Send Identify");
  expect(lastPayload("/nickserv")).toEqual({ action: "identify", useDefaultPassword: true, savePerform: true });
});

it("omits an untouched password from settings and clears only on explicit request", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  setState({ view: "settings", nickServModal: null });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const input = host.querySelector<HTMLInputElement>('input[type="password"]')!;
  expect(input.value).toBe("");
  expect(input.placeholder).toBe("•••••••• (saved — type to replace)");
  typeValue(host.querySelector<HTMLInputElement>('input[type="email"]')!, "other@example.com");
  vi.mocked(fetch).mockResolvedValueOnce(Response.json(state.settings));
  await click("Save");
  expect(lastPayload("/settings")).not.toHaveProperty("defaultNickServPassword");
  typeValue(input, "replacement");
  vi.mocked(fetch).mockResolvedValueOnce(Response.json(state.settings));
  await click("Save");
  expect(lastPayload("/settings").defaultNickServPassword).toBe("replacement");
  expect(input.value).toBe("");
  await click("Clear");
  vi.mocked(fetch).mockResolvedValueOnce(Response.json({ ...state.settings, hasDefaultNickServPassword: false }));
  await click("Save");
  expect(lastPayload("/settings").defaultNickServPassword).toBe("");
  expect(input.placeholder).toBe("");
});

it("keeps paused downloads in the queue and sends row and bulk actions", async () => {
  const { App } = await import("./App");
  const { handleEvent, setState } = await import("./lib/store");
  setState({ view: "downloads" });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await click("Pause");
  expect(calls).toContain("POST /api/xdcc/transfers/t1/pause");

  const paused = { ...state.transfers[0], status: "paused" as const, speedBps: 0 };
  act(() => handleEvent({ type: "transfer_update", data: paused }));
  expect(host.textContent).toContain("Active & queued (1)");
  expect(host.textContent).toContain("Paused");
  expect(host.textContent).toContain("No finished transfers yet.");
  expect(host.querySelector('[title="Open Downloads"]')).toBeNull();
  const checkbox = host.querySelector<HTMLInputElement>('label[title="Auto-resume on restart"] input')!;
  await act(async () => checkbox.click());
  expect(calls).toContain("PATCH /api/xdcc/transfers/t1");
  expect(lastPayload("/transfers/t1")).toEqual({ autoResume: true });
  await click("Resume");
  expect(calls).toContain("POST /api/xdcc/transfers/t1/resume");
  act(() => handleEvent({ type: "transfer_update", data: { ...paused, id: "t2", autoResume: true } }));
  await click("Auto-resume all: Mixed");
  expect(lastPayload("/transfers/auto-resume")).toEqual({ enabled: true });
  act(() => handleEvent({ type: "transfer_update", data: { ...paused, autoResume: true } }));
  expect(checkbox.checked).toBe(true);
  await click("Auto-resume all: On");
  expect(lastPayload("/transfers/auto-resume")).toEqual({ enabled: false });
  await click("Resume all (2)");
  expect(calls).toContain("POST /api/xdcc/transfers/resume-all");
});

it("updates the Alerts badge, current rows and history from live events", async () => {
  const { App } = await import("./App");
  const { handleEvent, setState } = await import("./lib/store");
  setState({ view: "alerts" });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const issue = {
    id: "a1", key: "chan:n1:#test", category: "channel", networkId: "n1", networkName: "Sample",
    target: "#test", title: "Cannot join channel", message: "Bad key", status: "active",
    count: 1, createdAt: 1, updatedAt: 1, resolvedAt: null, resolutionNote: null,
  } as const;
  const tab = [...host.querySelectorAll("nav button")].find(b => b.textContent?.includes("Alerts"))!;
  act(() => handleEvent({ type: "alert_update", data: issue }));
  act(() => handleEvent({ type: "alert_update", data: { ...issue, count: 2 } }));
  expect(tab.textContent).toBe("Alerts1");
  expect(host.textContent).toContain("Current (1)");
  expect(host.textContent).toContain("×2");
  await click("Ack");
  expect(calls).toContain("POST /api/alerts/a1/ack");
  act(() => handleEvent({ type: "alert_update", data: {
    ...issue, status: "resolved", resolutionNote: "Joined #test", resolvedAt: 2, updatedAt: 2,
  } }));
  expect(tab.textContent).toBe("Alerts");
  expect(host.textContent).toContain("Joined #test");
  expect(host.textContent).toContain("History (1)");
  act(() => handleEvent({ type: "alerts_sync", data: [] }));
  expect(host.textContent).toContain("No past alerts.");
});

it("mutes individual buffers via the right-click context menu with timed options, checkmark, and server sync", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  setState({ view: "chat", muted: {} });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();

  // #chat has 2 unread + 1 mention in the fixture -> title reflects it
  expect(document.title).toBe("(1!) webircchat");
  expect(host.querySelector('aside [title="1 mention(s)"]')).not.toBeNull();

  // Open #chat's right-click / options menu and pick "For 1 Hour"
  const optionsBtn = host.querySelector<HTMLButtonElement>('aside button[aria-label="Options for chat"]')!;
  await act(async () => optionsBtn.click());
  const muteItem = [...host.querySelectorAll('[role="menu"] button')].find((b) => b.textContent?.includes("Mute"))!;
  await act(async () => muteItem.click());
  const oneHour = [...host.querySelectorAll('[role="menuitemradio"]')].find((b) => b.textContent?.includes("For 1 Hour"))!;
  await act(async () => oneHour.click());

  // #chat moves into the collapsed Muted sub-section, badges/title clear, and PATCH /api/ui-prefs syncs to server
  expect(document.title).toBe("webircchat");
  expect(host.querySelector('aside [title="1 mention(s)"]')).toBeNull();
  expect(calls).toContain("PATCH /api/ui-prefs");
  const mutedToggle = [...host.querySelectorAll("aside button")].find((b) => b.textContent?.includes("Muted"))!;
  expect(mutedToggle.textContent).toContain("1");

  // Unread counts of muted buffers show only while the sub-section is open
  const mutedUnread = () => host.querySelector('aside [title="2 unread"]')?.textContent;
  expect(mutedUnread()).toBeUndefined();
  await act(async () => mutedToggle.click());
  expect(mutedUnread()).toBe("2");
  expect(document.title).toBe("webircchat");
  await act(async () => mutedToggle.click());
  expect(mutedUnread()).toBeUndefined();

  // Expand Muted sub-section and reopen context menu -> "For 1 Hour" shows as checked
  await act(async () => mutedToggle.click());
  await act(async () => host.querySelector<HTMLButtonElement>('aside button[aria-label="Options for chat"]')!.click());
  const muteDur = [...host.querySelectorAll('[role="menu"] button')].find((b) => b.textContent?.includes("Mute duration"))!;
  await act(async () => muteDur.click());
  const checkedOpt = [...host.querySelectorAll('[role="menuitemradio"]')].find((b) => b.getAttribute("aria-checked") === "true")!;
  expect(checkedOpt.textContent).toContain("For 1 Hour");

  // Click Unmute inside the menu -> #chat returns out of Muted
  const unmuteMenuBtn = [...host.querySelectorAll('[role="menu"] button')].find((b) => b.textContent?.startsWith("Unmute"))!;
  await act(async () => unmuteMenuBtn.click());
  expect([...host.querySelectorAll("aside button")].find((b) => b.textContent?.includes("Muted"))).toBeUndefined();
});

it("avoids unread flicker on the active channel and excludes server-tracked announceUnread when hideAnnounces is enabled", async () => {
  const { App } = await import("./App");
  const { getState, handleEvent, openBuffer, setPrefs, setState } = await import("./lib/store");
  setState({ view: "chat", muted: {} });
  setPrefs({ hideAnnounces: true });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();

  // Open #chat so it is active and cleared
  await act(async () => openBuffer("n1", "#chat"));
  expect(document.title).toBe("webircchat");

  // Incoming announce on the active channel must not flash an unread badge or title count
  act(() => {
    handleEvent({ type: "message", data: msg(10, { target: "#chat", fromNick: "THE-SOURCE", text: "** Bandwidth Usage ** Current: 0.0KB/s" }) });
    handleEvent({ type: "channel_update", data: { networkId: "n1", target: "#chat", joined: true, topic: "", unread: 1, announceUnread: 1, mentions: 0 } });
  });
  expect(document.title).toBe("webircchat");
  expect(host.textContent).not.toContain("Bandwidth Usage");
  expect(getState().netStates.n1.buffers.find((b) => b.target === "#chat")?.users.map((u) => u.nick)).toEqual(["alice", "bob"]);

  // Switch to *status; server-tracked announceUnread survives reloads without showing false unread counts
  await act(async () => openBuffer("n1", "*status"));
  act(() => {
    handleEvent({ type: "channel_update", data: { ...buf("#chat", { unread: 204, announceUnread: 204 }), networkId: "n1" } });
  });
  expect(document.title).toBe("webircchat");

  const chatOptions = host.querySelector<HTMLButtonElement>('aside button[aria-label="Options for chat"]')!;
  await act(async () => chatOptions.click());
  expect(host.querySelector('[role="menu"]')!.textContent).not.toContain("Mark as read");
  act(() => { window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })); });

  // Two real human messages alongside 204 bot announces show only (2), and toggling hideAnnounces off shows (206)
  act(() => {
    handleEvent({ type: "channel_update", data: { ...buf("#chat", { unread: 206, announceUnread: 204 }), networkId: "n1" } });
  });
  expect(document.title).toBe("(2) webircchat");
  await act(async () => chatOptions.click());
  expect(host.querySelector('[role="menu"]')!.textContent).toContain("Mark as read");
  act(() => setPrefs({ hideAnnounces: false }));
  expect(document.title).toBe("(206) webircchat");
});

it("confirms Mark all read with Cancel focused by default and skips protected buffers", async () => {
  const { App } = await import("./App");
  const { handleEvent, setState } = await import("./lib/store");
  setState({ view: "chat", muted: {}, keepUnread: {} });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();

  // Add an unread query (Alice) alongside unread #chat (2 unread, 1 mention)
  act(() => {
    handleEvent({ type: "channel_update", data: { ...buf("Alice", { unread: 3, mentions: 3 }), networkId: "n1" } });
  });
  expect(document.title).toBe("(4!) webircchat");

  // Protect #chat from Mark all read via the context menu
  await act(async () => host.querySelector<HTMLButtonElement>('aside button[aria-label="Options for chat"]')!.click());
  const protectItem = [...host.querySelectorAll('[role="menuitemcheckbox"]')].find((b) => b.textContent?.includes("Protect from Mark all read"))!;
  await act(async () => protectItem.click());

  // Click Mark all read -> confirmation dialog opens with Cancel focused by default
  const readAllBtn = host.querySelector<HTMLButtonElement>('aside button[aria-label="Mark all read"]')!;
  await act(async () => readAllBtn.click());
  const dialog = host.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("Mark all as read?");
  expect(dialog.textContent).toContain("#chat (Sample)");
  const cancelBtn = [...dialog.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Cancel")!;
  expect(document.activeElement).toBe(cancelBtn);

  // Clicking Cancel changes nothing
  await act(async () => cancelBtn.click());
  expect(host.querySelector('[role="dialog"]')).toBeNull();
  expect(document.title).toBe("(4!) webircchat");

  // Re-open and confirm -> Alice is cleared, protected #chat keeps its 1 mention
  await act(async () => readAllBtn.click());
  await click("Mark all read");
  expect(host.querySelector('[role="dialog"]')).toBeNull();
  expect(document.title).toBe("(1!) webircchat");
});

it("toggles XDCC announce and join/part/quit filters from both the chat header menu and sidebar context menu", async () => {
  const { App } = await import("./App");
  const { openBuffer, setPrefs, setState } = await import("./lib/store");
  setState({ view: "chat", muted: {} });
  setPrefs({ hideAnnounces: false, showEvents: true });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await act(async () => openBuffer("n1", "#chat"));
  await flush();

  // Initially join line is visible
  expect(host.textContent).toContain("carol joined");

  // Open chat header Filter menu and hide joins, parts & quits
  const filterBtn = host.querySelector<HTMLButtonElement>('header button[aria-label="Channel filters"]')!;
  await act(async () => filterBtn.click());
  const hideEvents = [...host.querySelectorAll('[role="menuitemcheckbox"]')].find((b) =>
    b.textContent?.includes("Hide joins, parts & quits"),
  )!;
  expect(hideEvents.getAttribute("aria-checked")).toBe("false");
  await act(async () => hideEvents.click());
  expect(host.textContent).not.toContain("carol joined");

  // Sidebar context menu Filter submenu reflects the synced checkmark
  await act(async () => host.querySelector<HTMLButtonElement>('aside button[aria-label="Options for chat"]')!.click());
  const filterItem = [...host.querySelectorAll('[role="menu"] button')].find((b) => b.textContent?.trim() === "Filter")!;
  await act(async () => filterItem.click());
  const subHideEvents = [...host.querySelectorAll('[aria-label="Channel filters"] [role="menuitemcheckbox"]')].find((b) =>
    b.textContent?.includes("Hide joins, parts & quits"),
  )!;
  expect(subHideEvents.getAttribute("aria-checked")).toBe("true");
});

it("redacts hostnames, IPs, and emails when Streamer Mode is toggled on", async () => {
  const { App } = await import("./App");
  const { handleEvent, openBuffer, setPrefs, setState } = await import("./lib/store");
  setState({ view: "chat", muted: {} });
  setPrefs({ streamerMode: false });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await act(async () => openBuffer("n1", "SaslServ"));
  act(() => {
    handleEvent({
      type: "message",
      data: msg(50, {
        target: "SaslServ",
        type: "notice",
        fromNick: "SaslServ",
        text: "Last login from: \x02~wirc2781@business-176-095-233-179.static.arcor-ip.net\x02 on Dec 21 13:39:53 2026 +0000.",
      }),
    });
  });
  expect(host.textContent).toContain("business-176-095-233-179.static.arcor-ip.net");

  const toggle = host.querySelector<HTMLButtonElement>('aside button[aria-label="Enable Streamer Mode"]')!;
  await act(async () => toggle.click());
  expect(host.textContent).not.toContain("business-176-095-233-179.static.arcor-ip.net");
  expect(host.textContent).toContain("~wirc2781@[host hidden]");
  expect(host.textContent).toContain("13:39:53");
});

it("caches fetched channel lists for instant reopen and supports Wrap topics toggle", async () => {
  const { App } = await import("./App");
  const { closeChannelList, handleEvent, setState } = await import("./lib/store");
  setState({ view: "chat", channelList: null, channelListCache: {} });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();

  const browseBtn = host.querySelector<HTMLButtonElement>('aside button[aria-label="Browse channel list"]')!;
  await act(async () => browseBtn.click());
  expect(calls.filter((c) => c.endsWith("/send"))).toHaveLength(1);

  act(() => {
    handleEvent({
      type: "channel_list",
      data: { networkId: "n1", status: "done", channels: [{ channel: "#long", users: 42, topic: "A very long channel topic with rules" }] },
    });
  });
  const topicCell = () => host.querySelector("tbody td:last-child")!;
  expect(topicCell().className).toContain("truncate");

  const wrapBox = [...host.querySelectorAll("label")].find((l) => l.textContent?.includes("Wrap topics"))!.querySelector("input")!;
  await act(async () => wrapBox.click());
  expect(topicCell().className).toContain("whitespace-normal");

  // Close and reopen -> served immediately from cache without another /list send
  act(() => closeChannelList());
  await act(async () => browseBtn.click());
  expect(calls.filter((c) => c.endsWith("/send"))).toHaveLength(1);
  expect(host.textContent).toContain("A very long channel topic with rules");
});

it("shows Username and Password inputs when server requires AUTH_USERNAME", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      const auth = new Headers(init?.headers).get("authorization");
      if (auth !== "Bearer pat:secret") {
        return new Response(JSON.stringify({ error: "Unauthorized", usernameRequired: true }), { status: 401 });
      }
      const body = url.includes("/messages") ? history : url.includes("/state") ? state : { basePath: "" };
      return new Response(JSON.stringify(body), { status: 200 });
    }),
  );
  setState({ ready: false, authRequired: false, authUsernameRequired: false, channelList: null });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();

  const dialog = host.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("Username");
  expect(dialog.textContent).toContain("Password");
  const userInput = dialog.querySelector<HTMLInputElement>('input[type="text"]')!;
  const passInput = dialog.querySelector<HTMLInputElement>('input[type="password"]')!;
  typeValue(userInput, "pat");
  typeValue(passInput, "secret");
  await click("Sign in");
  await flush();
  expect(host.querySelector('[role="dialog"]')).toBeNull();
  expect(host.textContent).toContain("Sample");
});

it("shows optional First-run identity setup on a fresh instance and allows saving or skipping", async () => {
  const { App } = await import("./App");
  const { setPrefs, setState } = await import("./lib/store");
  const freshState = {
    ...state,
    networks: [],
    states: [],
    settings: { ...state.settings, defaultNick: "", defaultUsername: "wirc1234", defaultNickServEmail: "" },
  };
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      calls.push(`${init?.method ?? "GET"} ${url}`);
      const body = url.includes("/state") ? freshState : url.includes("/settings") ? { ...freshState.settings, defaultNick: "alex" } : { basePath: "" };
      return new Response(JSON.stringify(body), { status: 200 });
    }),
  );
  setState({ ready: false, networks: [], netStates: {}, channelList: null, firstRunOpen: false });
  setPrefs({ onboardingDismissed: false });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();

  const dialog = host.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("Welcome to webircchat — Quick setup");
  expect(dialog.textContent).toContain("Skip for now");

  const nickInput = dialog.querySelector<HTMLInputElement>('input[placeholder="e.g. alex"]')!;
  typeValue(nickInput, "alex");
  await click("Save & continue");
  await flush();
  expect(lastPayload("/settings")).toMatchObject({
    defaultNick: "alex",
    defaultAltNick: "alex_",
    defaultUsername: "alex",
  });
  expect(host.querySelector('[role="dialog"]')).toBeNull();
});

it("opens the First-start setup guide and Factory reset confirmation from Settings", async () => {
  const { App } = await import("./App");
  const { setPrefs, setState } = await import("./lib/store");
  setPrefs({ streamerMode: false });
  setState({ view: "settings", firstRunOpen: false, channelList: null });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();

  await click("First-start setup guide");
  const setupDialog = host.querySelector('[role="dialog"]')!;
  expect(setupDialog.textContent).toContain("Welcome to webircchat — Quick setup");
  const setupCancel = [...setupDialog.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Cancel")!;
  await act(async () => setupCancel.click());
  expect(host.querySelector('[role="dialog"]')).toBeNull();

  await click("Factory reset…");
  const dialog = host.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("Factory reset webircchat?");
  const cancelBtn = [...dialog.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Cancel")!;
  expect(document.activeElement).toBe(cancelBtn);
  await act(async () => cancelBtn.click());
  expect(host.querySelector('[role="dialog"]')).toBeNull();

  const versionSelect = host.querySelector<HTMLSelectElement>('select[aria-label="CTCP VERSION preset"]')!;
  expect(versionSelect.value).toBe("");
  expect(versionSelect.selectedOptions[0].textContent).toBe("WebIRCChat 1.3 (Default)");
  await act(async () => {
    versionSelect.value = "HexChat 2.16.1";
    versionSelect.dispatchEvent(new Event("change", { bubbles: true }));
  });
  const extractCb = [...host.querySelectorAll("label")]
    .find((l) => l.textContent?.includes("Auto-extract archives on download complete"))!
    .querySelector<HTMLInputElement>('input[type="checkbox"]')!;
  const deleteCb = [...host.querySelectorAll("label")]
    .find((l) => l.textContent?.includes("Delete source archive after successful extraction"))!
    .querySelector<HTMLInputElement>('input[type="checkbox"]')!;
  expect(deleteCb.disabled).toBe(true);
  await act(async () => extractCb.click());
  expect(deleteCb.disabled).toBe(false);
  await act(async () => deleteCb.click());
  await click("Save");
  await flush();
  expect(lastPayload("/settings")).toMatchObject({
    ctcpVersion: "HexChat 2.16.1",
    autoExtract: true,
    deleteArchiveAfterExtract: true,
  });

  await click("Edit list");
  const pwBox = host.querySelector<HTMLTextAreaElement>('textarea[aria-label="Archive passwords"]')!;
  expect(pwBox).toBeTruthy();
  typeValue(pwBox, "#change_me\nexample.org\n");
  await click("Save passwords");
  await flush();
  expect(lastPayload("/extract-passwords")).toMatchObject({ content: "#change_me\nexample.org\n" });
});

it("saves the default CTCP VERSION as empty and keeps presets and custom text", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  const base = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation(async (url, init) => {
    if (String(url).endsWith("/api/config")) return Response.json({ basePath: "", defaultCtcpVersion: "WebIRCChat 1.4" });
    // Like the server, return the saved settings.
    if (String(url).endsWith("/settings") && init?.body) return Response.json({ ...state.settings, ...JSON.parse(String(init.body)) });
    return base(url, init);
  });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const load = async (ctcpVersion: string) => {
    await act(async () => setState({ view: "settings", settings: { ...state.settings, ctcpVersion } }));
    await flush();
  };
  const select = () => host.querySelector<HTMLSelectElement>('select[aria-label="CTCP VERSION preset"]')!;
  const custom = () => host.querySelector<HTMLInputElement>('input[aria-label="Custom CTCP VERSION"]');
  const pick = (value: string) =>
    act(async () => {
      select().value = value;
      select().dispatchEvent(new Event("change", { bubbles: true }));
    });
  const saved = async () => {
    await click("Save");
    await flush();
    return lastPayload("/settings").ctcpVersion;
  };

  await load("");
  expect(select().value).toBe("");
  expect(select().options[0].textContent).toBe("WebIRCChat 1.4 (Default)");
  await load("WebIRCChat 1.4");
  expect(select().value).toBe("");
  await load("My client 7");
  expect(select().value).toBe("__custom__");
  expect(custom()!.value).toBe("My client 7");

  await pick("");
  expect(custom()).toBeNull();
  expect(await saved()).toBe("");
  await pick("mIRC v7.75");
  expect(await saved()).toBe("mIRC v7.75");
  expect(select().value).toBe("mIRC v7.75");

  await pick("__custom__");
  typeValue(custom()!, "");
  expect(select().value).toBe("__custom__");
  typeValue(custom()!, " Client 42 ");
  expect(await saved()).toBe("Client 42");
  expect(select().value).toBe("__custom__");
  typeValue(custom()!, "");
  expect(await saved()).toBe("");
  expect(select().value).toBe("");
});

it("marks banned channels in ChannelListModal and confirms before joining", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  const bannedState: State = {
    ...state,
    alerts: [
      {
        id: "a-ban",
        key: "chan:n1:#zw-chat",
        category: "channel",
        networkId: "n1",
        networkName: "Sample",
        target: "#ZW-CHAT",
        title: "Cannot join channel",
        message: "#ZW-CHAT: Cannot join channel (+b)",
        status: "acknowledged",
        resolutionNote: null,
        count: 1,
        createdAt: 1_700_000_000_000,
        updatedAt: 1_700_000_000_000,
        resolvedAt: null,
      },
    ],
  };
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      calls.push(`${init?.method ?? "GET"} ${url}`);
      const body = url.includes("/messages") ? history : url.includes("/state") ? bannedState : { basePath: "" };
      return new Response(JSON.stringify(body), { status: 200 });
    }),
  );
  setState({
    view: "chat",
    channelList: {
      networkId: "n1",
      status: "done",
      channels: [
        { channel: "#ZW-CHAT", users: 42, topic: "Chat room" },
        { channel: "#general", users: 100, topic: "General" },
      ],
    },
  });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await flush();

  const listDialog = host.querySelector('[role="dialog"]')!;
  expect(listDialog.textContent).toContain("Banned");

  const zwRow = [...listDialog.querySelectorAll("tr")].find((r) => r.textContent?.includes("ZW-CHAT"))!;
  const joinBtn = zwRow.querySelector("button")!;
  await act(async () => joinBtn.click());

  const dialogs = [...host.querySelectorAll('[role="dialog"]')];
  expect(dialogs).toHaveLength(2);
  const confirm = dialogs[1];
  expect(confirm.textContent).toContain("Join banned channel #ZW-CHAT?");
  const cancelBtn = [...confirm.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Cancel")!;
  expect(document.activeElement).toBe(cancelBtn);

  // Cancel prevents joining
  await act(async () => cancelBtn.click());
  expect(host.querySelectorAll('[role="dialog"]')).toHaveLength(1);

  // Confirming proceeds with the join
  await act(async () => joinBtn.click());
  const confirm2 = host.querySelectorAll('[role="dialog"]')[1];
  const retryBtn = [...confirm2.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Try joining anyway")!;
  await act(async () => retryBtn.click());
  await flush();
  expect(host.querySelectorAll('[role="dialog"]')).toHaveLength(0);
});

it("shows live cooldown timers in NickServModal and ChannelListModal", async () => {
  const { App } = await import("./App");
  const { bufKey, setState } = await import("./lib/store");
  const now = Date.now();
  setState({
    view: "chat",
    channelList: {
      networkId: "n1",
      status: "cooldown",
      channels: [],
      message: "You must be connected for at least 60 seconds before you can use this command",
      retryAt: now + 45_000,
    },
    nickServModal: { networkId: "n1" },
    netStates: {
      n1: {
        ...state.states[0],
        connectedAt: now - 10_000,
        nickSince: now - 10_000,
      },
    },
    messages: {
      [bufKey("n1", "NickServ")]: [
        msg(99, {
          target: "NickServ",
          type: "notice",
          fromNick: "NickServ",
          text: "You must have been using this nick for at least 30 seconds to register.",
          timestamp: now,
        }),
      ],
    },
  });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();

  const text = host.textContent ?? "";
  expect(text).toContain("Server warmup cooldown");
  expect(text).toContain("Automatically retrying /list in");
  expect(text).toContain("Server cooldown: ready in");
  expect(text).toContain("Auto-send when ready");
});

it("lists Search channels with their network and filters by both on the server", async () => {
  const { App } = await import("./App");
  const { getState, setState } = await import("./lib/store");
  const pack = (networkId: string, channel: string, bot: string, filename: string) => ({ source: "local", host: "irc.example.net", networkId, channel, bot, packNumber: 1, filename });
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation(async (url, init) => {
    if (!String(url).includes("/xdcc/search")) return original(url, init);
    calls.push(`GET ${url}`);
    const params = new URL(String(url), "http://x").searchParams;
    const quiet = params.get("networkId") === "n2";
    if (params.get("bot") === "Both") return Response.json({
      results: ["n1", "n2"].filter((id) => !params.has("networkId") || params.get("networkId") === id).map((id) => pack(id, "#warez", "Both", `${id}.mkv`)),
      networkChannels: [{ networkId: "n1", channel: "#warez" }, { networkId: "n2", channel: "#warez" }],
      bots: ["Both", "SourceBot", "ZombieBot"],
    });
    return Response.json({
      results: [quiet ? pack("n2", "#warez", "ZombieBot", "quiet.mkv") : pack("n1", "#warez", "SourceBot", "busy.mkv")],
      channels: ["#THE.SOURCE", "#WAREZ", "#warez"],
      networkChannels: [{ networkId: "n1", channel: "#WAREZ" }, { networkId: "n1", channel: "#THE.SOURCE" }, { networkId: "n2", channel: "#warez" }, { networkId: "gone", channel: "#old" }],
      bots: quiet ? ["Both", "ZombieBot"] : ["Both", "SourceBot", "ZombieBot"],
    });
  });
  setState({ view: "search" });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const select = (label: string) => host.querySelector<HTMLSelectElement>(`select[aria-label="${label}"]`)!;
  const choose = async (label: string, value: string) => {
    await act(async () => {
      select(label).value = value;
      select(label).dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flush();
  };
  const lastSearch = () => new URL(calls.filter((c) => c.includes("/xdcc/search")).at(-1)!.slice(4), "http://x").searchParams;
  await act(async () => setState({ networks: [...getState().networks, { ...getState().networks[0], id: "n2", name: "Another" }] }));
  expect([...select("Filter by channel").options].map((o) => o.text)).toEqual(["All channels", "#old", "#THE.SOURCE (Sample)", "#warez (Another)", "#WAREZ (Sample)"]);
  const resetButton = () => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Reset search")!;
  expect(resetButton().disabled).toBe(true);

  // A selected bot narrows the channels and stays selected when one is picked.
  await choose("Filter by bot", "Both");
  expect([...select("Filter by channel").options].map((o) => o.text)).toEqual(["All channels of Both (2)", "#warez (Another)", "#warez (Sample)"]);
  await choose("Filter by channel", "n2 #warez");
  expect(lastSearch().get("bot")).toBe("Both");
  expect(host.textContent).toContain("n2.mkv");
  expect(host.textContent).not.toContain("n1.mkv");
  await choose("Filter by channel", "");
  expect(host.textContent).toContain("n1.mkv");
  await choose("Filter by channel", "n2 #warez");
  await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="Clear bot selection"]')!.click());
  await flush();
  expect(host.querySelector('[aria-label="Clear bot selection"]')).toBeNull();
  expect(lastSearch().get("channel")).toBe("#warez");
  expect(lastSearch().get("networkId")).toBe("n2");
  expect(lastSearch().has("bot")).toBe(false);
  expect(select("Filter by bot").value).toBe("");
  expect(host.textContent).toContain("quiet.mkv");
  await click("Refresh");
  expect(lastSearch().get("networkId")).toBe("n2");
  await choose("Filter by channel", "");
  expect(lastSearch().has("channel")).toBe(false);
  expect(lastSearch().has("networkId")).toBe(false);
  expect(host.textContent).toContain("busy.mkv");

  // Reset clears the text, channel, bot and sorting together.
  await choose("Filter by bot", "Both");
  await choose("Filter by channel", "n2 #warez");
  const input = host.querySelector<HTMLInputElement>('input[placeholder^="Search filename"]')!;
  typeValue(input, "n2");
  await click("Size");
  await click("Reset search");
  await flush();
  expect([input.value, select("Filter by channel").value, select("Filter by bot").value]).toEqual(["", "", ""]);
  expect([lastSearch().get("q"), lastSearch().has("channel"), lastSearch().has("networkId"), lastSearch().has("bot")]).toEqual(["", false, false, false]);
  expect(host.textContent).toContain("busy.mkv");
  expect(resetButton().disabled).toBe(true);
});

it("shows when Search packs were announced and gets the oldest ones from the server", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  const pack = (packNumber: number, filename: string, sizeBytes: number, updatedAt?: number) => ({ source: "local", host: "irc.example.net", networkId: "n1", channel: "#warez", bot: "Bot", packNumber, filename, sizeBytes, updatedAt });
  const hour = 3_600_000, recent = Date.now() - 3 * hour;
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation(async (url, init) => {
    if (!String(url).includes("/xdcc/search")) return original(url, init);
    calls.push(`GET ${url}`);
    return Response.json({
      results: String(url).includes("order=oldest") ? [pack(1, "ancient.mkv", 5, 1_000_000_000_000), pack(2, "old.mkv", 4, 1_100_000_000_000)] : [pack(9, "new.mkv", 2, recent), pack(8, "newish.mkv", 1, recent - 48 * hour), pack(7, "undated.mkv", 3)],
    });
  });
  setState({ view: "search", channelList: null, nickServModal: null });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const searches = () => calls.filter((c) => c.includes("/xdcc/search"));
  const lastOrder = () => new URL(searches().at(-1)!.slice(4), "http://x").searchParams.get("order");
  const names = () => [...host.querySelectorAll("tbody tr")].map((row) => row.querySelector("td")!.textContent);
  const sorting = () => [...host.querySelectorAll("th[aria-sort]")].map((th) => `${th.textContent} ${th.getAttribute("aria-sort")}`);
  const resetButton = () => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Reset search")!;
  const expectDefault = () => {
    expect(lastOrder()).toBeNull();
    expect(names()).toEqual(["new.mkv", "newish.mkv", "undated.mkv"]);
    expect(sorting()).toEqual(["Announced descending"]);
    expect(resetButton().disabled).toBe(true);
  };
  expectDefault();
  const cells = [...host.querySelectorAll("tbody tr")].map((row) => row.querySelectorAll("td")[4]);
  expect(cells.map((c) => c.textContent)).toEqual(["3h ago", "2d ago", "—"]);
  expect(cells.map((c) => c.getAttribute("title"))).toEqual([new Date(recent).toLocaleString(), new Date(recent - 48 * hour).toLocaleString(), null]);

  await click("Announced");
  await flush();
  expect(lastOrder()).toBe("oldest");
  expect(names()).toEqual(["ancient.mkv", "old.mkv"]);
  expect(sorting()).toEqual(["Announced ascending"]);
  expect(resetButton().disabled).toBe(false);
  await click("Refresh");
  await flush();
  expect(lastOrder()).toBe("oldest");
  await click("Announced");
  await flush();
  expectDefault();

  // Other columns sort the newest packs, without another request.
  await click("Announced");
  await flush();
  await click("Size");
  await flush();
  expect(lastOrder()).toBeNull();
  expect(names()).toEqual(["newish.mkv", "new.mkv", "undated.mkv"]);
  const before = searches().length;
  await click("Size");
  await flush();
  expect(names()).toEqual(["undated.mkv", "new.mkv", "newish.mkv"]);
  await click("Announced");
  await flush();
  expect(searches().length).toBe(before);
  expectDefault();

  await click("Announced");
  await flush();
  await click("Reset search");
  await flush();
  expectDefault();
});

it("exports the displayed Search results with the executed query", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  const { dayKey } = await import("./lib/format");
  const pack = (packNumber: number, bot: string, filename: string, sizeBytes: number) => ({ source: "local", host: "irc.example.net", networkId: "n1", channel: "#warez", bot, packNumber, filename, sizeBytes });
  const original = vi.mocked(fetch).getMockImplementation()!;
  let release: (() => void) | undefined;
  vi.mocked(fetch).mockImplementation(async (url, init) => {
    if (!String(url).includes("/xdcc/search")) return original(url, init);
    const params = new URL(String(url), "http://x").searchParams;
    if (params.get("order") === "oldest") await new Promise<void>((resolve) => (release = resolve));
    const all = params.get("q") === "Show 1080p" ? [pack(1, "BotA", "big.mkv", 3000), pack(2, "BotB", "other.mkv", 2000), pack(3, "BotA", "small.mkv", 1000)] : [];
    return Response.json({ results: all.filter((r) => !params.get("bot") || r.bot === params.get("bot")), networkChannels: [{ networkId: "n1", channel: "#warez" }], bots: ["BotA", "BotB"] });
  });
  const blobs: Blob[] = [];
  const names: string[] = [];
  const createUrl = vi.spyOn(URL, "createObjectURL").mockImplementation((blob) => `blob:test-${blobs.push(blob as Blob)}`);
  const anchorClick = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    expect(this.href).toBe(`blob:test-${blobs.length}`);
    names.push(this.download);
  });
  onTestFinished(() => {
    createUrl.mockRestore();
    anchorClick.mockRestore();
  });
  setState({ view: "search", channelList: null, nickServModal: null });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const exportButton = () => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Export results")!;
  const exported = async () => {
    await act(async () => exportButton().click());
    return blobs.at(-1)!.text();
  };
  const files = (text: string) => [...text.matchAll(/^\S+\.mkv/gm)].map(String);
  const choose = async (label: string, value: string) => {
    const select = host.querySelector<HTMLSelectElement>(`select[aria-label="${label}"]`)!;
    await act(async () => {
      select.value = value;
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flush();
  };
  expect(exportButton().disabled).toBe(true);

  const input = host.querySelector<HTMLInputElement>('input[placeholder^="Search filename"]')!;
  typeValue(input, "Show 1080p");
  expect(exportButton().disabled).toBe(true);
  await act(async () => host.querySelector<HTMLButtonElement>('form button[type="submit"]')!.click());
  await flush();
  expect(exportButton().disabled).toBe(false);

  // An edit that was not submitted does not change the export.
  typeValue(input, "something else");
  let text = await exported();
  expect(names).toEqual([`webircchat-search-show-1080p-${dayKey(Date.now())}.txt`]);
  expect(blobs[0].type).toBe("text/plain;charset=utf-8");
  expect(text).toContain("Search:   Show 1080p\nSort:     Announced (newest first)\n");
  expect(files(text)).toEqual(["big.mkv", "other.mkv", "small.mkv"]);

  // While the server still gets the oldest packs, the export names the order on screen.
  await click("Announced");
  expect(await exported()).toContain("Sort:     Announced (newest first)\n");
  typeValue(input, "Show 1080p");
  await act(async () => release!());
  await flush();
  // That search ran with the unsubmitted text and found nothing.
  expect(exportButton().disabled).toBe(true);
  await act(async () => host.querySelector<HTMLButtonElement>('form button[type="submit"]')!.click());
  await act(async () => release!());
  await flush();
  expect(await exported()).toContain("Sort:     Announced (oldest first)\n");
  await click("Size");
  await flush();

  await choose("Filter by bot", "BotA");
  await choose("Filter by channel", "n1 #warez");
  text = await exported();
  expect(text).toContain("Search:   Show 1080p\nChannel:  #warez (Sample)\nBot:      BotA\nSort:     Size (smallest first)\n");
  expect(text).toContain("Results:  2 packs\n");
  expect(files(text)).toEqual(["small.mkv", "big.mkv"]);
});

it("scrolls Search back to the top on request and after a new search or sorting", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation(async (url, init) => String(url).includes("/xdcc/search")
    ? Response.json({ results: [{ source: "local", host: "irc.example.net", networkId: "n1", channel: "#warez", bot: "Bot", packNumber: 1, filename: "a.mkv" }], totalIndexed: 417469 })
    : original(url, init));
  setState({ view: "search", channelList: null, nickServModal: null });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const list = host.querySelector("table")!.parentElement!;
  const button = () => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Back to top");
  const scroll = (top: number) => act(async () => {
    list.scrollTop = top;
    list.dispatchEvent(new Event("scroll"));
  });
  await scroll(200);
  expect(button()).toBeUndefined();
  await scroll(900);
  expect(button()).toBeTruthy();
  const scrollTo = vi.fn();
  Object.assign(list, { scrollTo });
  await act(async () => button()!.click());
  expect(scrollTo).toHaveBeenCalledWith({ top: 0, behavior: "smooth" });
  // Without scrollTo, it jumps.
  Object.assign(list, { scrollTo: undefined });
  await act(async () => button()!.click());
  expect(list.scrollTop).toBe(0);

  for (const label of ["Refresh", "Search", "Size", "Reset search"]) {
    await scroll(900);
    expect(button()).toBeTruthy();
    if (label === "Search") await act(async () => host.querySelector<HTMLButtonElement>('form button[type="submit"]')!.click());
    else await click(label);
    await flush();
    expect([label, list.scrollTop, button()]).toEqual([label, 0, undefined]);
  }
});

it("uses custom request rules from state in Search and reloads them on Refresh", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  const rule = {
    id: "custom", host: "example.net", announceChannel: "#packs",
    requestChannel: "#chat", commandPrefix: "!fetch", note: "Use the chat channel.",
  };
  let refreshed = false;
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    calls.push(url);
    if (url.includes("/request-rules")) {
      if (!refreshed) return new Response(null, { status: 503 });
      return Response.json({ rules: [{ ...rule, commandPrefix: "!new" }] });
    }
    if (url.includes("/state")) return Response.json({ ...state, requestRules: [rule] });
    if (url.includes("/messages")) return Response.json(history);
    if (url.includes("/xdcc/search")) return Response.json({
      results: [{ source: "local", host: "irc.example.net", networkId: "n1", channel: "#packs",
        bot: "Bot", packNumber: 8, filename: "example.mkv" }],
    });
    return Response.json({ basePath: "" });
  }));
  setState({ view: "search", channelList: null, nickServModal: null });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const button = () => [...host.querySelectorAll<HTMLButtonElement>("tbody button")][0];
  expect([button().textContent, button().title]).toEqual(["!fetch", 'Send "!fetch example.mkv" in #chat']);
  refreshed = true;
  await click("Refresh");
  expect([button().textContent, button().title]).toEqual(["!new", 'Send "!new example.mkv" in #chat']);
  expect(calls.some((url) => url.includes("/xdcc/import") || url.includes("/xdcc/transfers"))).toBe(false);
});

const channelRequestRule = {
  id: "secure", host: "example.net", announceChannel: "#packs",
  requestChannel: "#lounge", commandPrefix: "!get", sslCommandPrefix: "!sget", note: "Request in #lounge.",
};
/** Serves one rule and its packs. `respond` answers the channel requests, whose bodies end up in `sent`. */
function mockChannelRequests(opts: { preferSslDcc: boolean; results?: object[]; messages?: Message[]; respond?: () => Response | Promise<Response>; duplicate?: boolean }) {
  const sent: unknown[] = [];
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation(async (input, init) => {
    const url = String(input);
    if (url.includes("/xdcc/channel-request")) {
      sent.push(JSON.parse(String(init?.body)));
      return opts.respond?.() ?? Response.json({ ok: true, networkId: "n1", channel: "#Lounge", command: "" });
    }
    if (opts.duplicate && url.includes("/check-duplicate")) return Response.json([{ duplicate: true, filename: "a.mkv", reasons: [] }]);
    const res = await original(input, init);
    if (url.includes("/state")) return Response.json({
      ...state,
      requestRules: [channelRequestRule],
      settings: { ...state.settings, preferSslDcc: opts.preferSslDcc },
      states: [{ ...state.states[0], buffers: [buf("*status", { joined: false }), buf("#packs")] }],
    });
    if (url.includes("/xdcc/search")) return Response.json({ results: opts.results ?? [] });
    if (url.includes("/messages")) return Response.json(opts.messages ?? []);
    return res;
  });
  return sent;
}
const requestResult = (bot: string, packNumber: number, filename: string) => ({ source: "local", host: "irc.example.net", networkId: "n1", channel: "#PACKS", bot, packNumber, filename });
const noQueueRequests = () => expect(calls.filter((c) => c.includes("/xdcc/import") || c.includes("/xdcc/transfers"))).toEqual([]);

it("sends !get or !sget from Search with one click", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  let release!: (r: Response) => void;
  const sent = mockChannelRequests({
    preferSslDcc: true,
    results: [requestResult("TS-BOT1", 42, "Active.mkv"), requestResult("TS|p|BOT2", 7, "Passive.mkv"), requestResult("TS-BOT3", 9, "")],
    respond: () => new Promise((resolve) => (release = resolve)),
  });
  setState({ view: "search", channelList: null, nickServModal: null, toasts: [] });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const buttons = () => [...host.querySelectorAll<HTMLButtonElement>("tbody button")];
  const labels = () => buttons().map((b) => `${b.textContent?.trim()}${b.disabled ? " (disabled)" : ""}`);
  expect(labels()).toEqual(["!sget", "!get", "!sget"]);
  expect(buttons().map((b) => b.title)).toEqual(['Send "!sget Active.mkv" in #lounge', 'Send "!get Passive.mkv" in #lounge', 'Send "!sget #9" in #lounge']);

  // A second click does nothing, even while another request is on the way.
  await act(async () => { buttons()[0].click(); buttons()[0].click(); });
  await flush();
  const first = release;
  await act(async () => buttons()[1].click());
  await flush();
  const second = release;
  expect(labels()).toEqual(["!sget (disabled)", "!get (disabled)", "!sget"]);
  await act(async () => buttons()[0].click());
  await flush();
  expect(sent).toEqual([
    { networkId: "n1", host: "irc.example.net", requestChannel: "#lounge", command: "!sget Active.mkv", bot: "TS-BOT1", packNumber: 42, filename: "Active.mkv" },
    { networkId: "n1", host: "irc.example.net", requestChannel: "#lounge", command: "!get Passive.mkv", bot: "TS|p|BOT2", packNumber: 7, filename: "Passive.mkv" },
  ]);
  expect(host.querySelector('[role="dialog"]')).toBeNull();

  // A failed request can be sent again.
  await act(async () => second(Response.json({ error: "Connect to Sample first" }, { status: 409 })));
  await act(async () => first(Response.json({ ok: true, networkId: "n1", channel: "#Lounge", command: "!sget Active.mkv" })));
  await flush();
  expect(labels()).toEqual(["Requested (disabled)", "!get", "!sget"]);
  expect(host.textContent).toContain("Connect to Sample first");
  expect(host.textContent).toContain("Sent !sget in #Lounge");
  noQueueRequests();
});

it("asks before a channel request for a file that was already downloaded", async () => {
  const { App } = await import("./App");
  const { answerDuplicatePrompt, getState, setState } = await import("./lib/store");
  const sent = mockChannelRequests({ preferSslDcc: false, results: [requestResult("TS-BOT1", 42, "a.mkv")], duplicate: true });
  setState({ view: "search", channelList: null, nickServModal: null, toasts: [] });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  for (const confirmed of [false, true]) {
    await click("!get");
    await flush();
    expect(getState().duplicatePrompts).toHaveLength(1);
    expect(sent).toEqual([]);
    await act(async () => answerDuplicatePrompt(confirmed));
    await flush();
    expect(sent).toHaveLength(confirmed ? 1 : 0);
  }
  expect(host.querySelector("tbody button")!.textContent).toBe("Requested");
});

it("sends !get or !sget from chat with one click", async () => {
  const { App } = await import("./App");
  const { openBuffer, setState } = await import("./lib/store");
  const packMessage = (id: number, bot: string, packNumber: number, filename: string) => msg(id, { target: "#packs", fromNick: bot, text: `#${packNumber} ${filename}`, detectedPacks: [{ bot, packNumber, filename }] as Message["detectedPacks"] });
  let fail = true;
  const sent = mockChannelRequests({
    preferSslDcc: true,
    messages: [packMessage(1, "TS-BOT1", 42, "Active.mkv"), packMessage(2, "TS|P|BOT2", 7, "Passive.mkv")],
    respond: () => fail ? Response.json({ error: "Joining #lounge timed out" }, { status: 409 }) : Response.json({ ok: true, networkId: "n1", channel: "#lounge", command: "" }),
  });
  setState({ view: "chat", channelList: null, nickServModal: null, toasts: [], messages: {}, history: {} });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await act(async () => openBuffer("n1", "#packs"));
  await flush();
  const button = (pack: string) => [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes(pack))!;
  expect([button("#42").textContent, button("#42").title]).toEqual(["!sget #42", 'Send "!sget Active.mkv" in #lounge']);
  expect([button("#7").textContent, button("#7").title]).toEqual(["!get #7", 'Send "!get Passive.mkv" in #lounge']);

  await act(async () => button("#42").click());
  await flush();
  expect(host.textContent).toContain("Joining #lounge timed out");
  expect([button("#42").textContent, button("#42").disabled]).toEqual(["!sget #42", false]);

  fail = false;
  await act(async () => { button("#42").click(); button("#42").click(); });
  await flush();
  await act(async () => button("#42").click());
  await act(async () => button("#7").click());
  await flush();
  expect([button("#42").textContent, button("#42").disabled]).toEqual(["Requested #42", true]);
  expect(button("#7").textContent).toBe("Requested #7");
  expect(sent).toMatchObject([{ command: "!sget Active.mkv" }, { command: "!sget Active.mkv" }, { command: "!get Passive.mkv", requestChannel: "#lounge", bot: "TS|P|BOT2", packNumber: 7 }]);
  expect(host.textContent).toContain("Sent !get in #lounge");
  expect(host.querySelector('[role="dialog"]')).toBeNull();
  noQueueRequests();
});

it("exports and clears chats from the context menu with toast feedback", async () => {
  const { App } = await import("./App");
  const { handleEvent, openBuffer, setPrefs, setState } = await import("./lib/store");
  setState({ view: "chat", muted: {}, messages: {}, history: {}, toasts: [] });
  setPrefs({ hideAnnounces: false, showEvents: true });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await act(async () => openBuffer("n1", "#chat"));
  await flush();
  act(() => handleEvent({ type: "channel_update", data: { ...buf("alice", { joined: false }), networkId: "n1" } }));

  const menu = async (name: string) => {
    await act(async () => host.querySelector<HTMLButtonElement>(`aside button[aria-label="Options for ${name}"]`)!.click());
    return [...host.querySelectorAll('[role="menu"] > button')].map((b) => b.textContent);
  };
  const choose = async (label: string, body: object) => {
    vi.mocked(fetch).mockResolvedValueOnce(Response.json(body));
    await click(label);
    await flush();
    expect(host.querySelector('[role="menu"]')).toBeNull();
  };
  expect((await menu("chat")).slice(-3)).toEqual(["Export chatlog (.txt)", "Clear chat", "Leave channel"]);
  await choose("Export chatlog (.txt)", { ok: true, filename: "log.txt", path: "/irc/chatlogs/log.txt", messageCount: 3 });
  expect(lastPayload("/networks/n1/export")).toEqual({ target: "#chat" });
  expect(host.textContent).toContain("Exported 3 messages to log.txt");

  expect((await menu("alice")).slice(-3)).toEqual(["Export chatlog (.txt)", "Clear chat", "Close conversation"]);
  await choose("Export chatlog (.txt)", { ok: true, filename: "", path: "", messageCount: 0 });
  expect(lastPayload("/networks/n1/export")).toEqual({ target: "alice" });
  expect(host.textContent).toContain("No messages to export");

  await menu("chat");
  await choose("Clear chat", { ok: true, exported: true, filename: "clear.txt", path: "/irc/chatlogs/clear.txt", messageCount: 3 });
  expect(lastPayload("/networks/n1/clear")).toEqual({ target: "#chat" });
  expect(host.textContent).toContain("Chat cleared (exported to clear.txt)");
  await menu("chat");
  await choose("Clear chat", { ok: true, exported: false, filename: "", path: "", messageCount: 0 });
  expect([...host.querySelectorAll(".toast-in")].at(-1)!.textContent).toBe("Chat cleared");
  // Clearing never sends /part.
  expect(calls).not.toContain("POST /api/networks/n1/send");

  // The status console has both actions, but nothing to leave or close.
  expect((await menu("*status")).slice(-2)).toEqual(["Export chatlog (.txt)", "Clear chat"]);
  await choose("Clear chat", { ok: true, exported: false, filename: "", path: "", messageCount: 0 });
  expect(lastPayload("/networks/n1/clear")).toEqual({ target: "*status" });
});

it("keeps the cleared notice and drops a history response from before the clear", async () => {
  const { App } = await import("./App");
  const { getState, handleEvent, loadHistory, openBuffer, setPrefs, setState } = await import("./lib/store");
  setState({ view: "chat", muted: {}, messages: {}, history: {}, toasts: [] });
  setPrefs({ hideAnnounces: false, showEvents: true });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await act(async () => openBuffer("n1", "#chat"));
  await flush();
  const log = () => getState().messages["n1\n#chat"].map((m) => m.text);
  const clear = (id: number) => act(() => {
    handleEvent({ type: "cleared", data: { networkId: "n1", target: "#chat" } });
    handleEvent({ type: "message", data: msg(id, { type: "system", fromNick: "", text: "Chat cleared (exported 3 messages to log.txt)" }) });
  });
  expect(host.textContent).toContain("hello");
  clear(4);
  await flush();
  expect(log()).toEqual(["Chat cleared (exported 3 messages to log.txt)"]);
  expect(host.textContent).toContain("Chat cleared (exported 3 messages to log.txt)");
  expect(host.textContent).not.toContain("carol joined");

  // The same when older messages are still loading.
  let respond!: (r: Response) => void;
  vi.mocked(fetch).mockReturnValueOnce(new Promise<Response>((r) => (respond = r)));
  const loading = loadHistory("n1", "#chat", true);
  clear(5);
  await act(async () => {
    respond(Response.json(history));
    await loading;
  });
  expect(log()).toEqual(["Chat cleared (exported 3 messages to log.txt)"]);
  expect(getState().history["n1\n#chat"]).toEqual({ loaded: true, loading: false, more: false });
  act(() => handleEvent({ type: "message", data: msg(6, { text: "after" }) }));
  expect(log()).toHaveLength(2);
});

it("shows the chatlog folder and saves the chatlog and retention settings", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  const base = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation(async (url, init) =>
    String(url).endsWith("/api/config") ? Response.json({ basePath: "", chatlogDir: "/irc/chatlogs", debugLogDir: "/cases", debugLogFile: "/cases/debug-2026-12-24_155100.txt" }) : base(url, init),
  );
  setState({ view: "settings", nickServModal: null, firstRunOpen: false });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const card = [...host.querySelectorAll("section")].find((s) => s.querySelector("h3")?.textContent === "Chatlogs & retention")!;
  expect(card.textContent).toContain("/irc/chatlogs");
  expect(host.textContent).toContain("DEBUG_LOG_DIR/cases");
  const trace = [...host.querySelectorAll("label")].find((l) => l.textContent?.includes("write PM & DCC trace log"))!;
  expect(trace.textContent).toContain("a new dated file starts");
  const toggle = trace.querySelector("input")!;
  expect(toggle.checked).toBe(false);
  await act(async () => toggle.click());
  expect(card.textContent).toContain("Auto-clear messages (live) older than");
  expect(card.textContent).toContain("Checked daily in all channels and conversations. You stay in your channels.");
  expect(card.textContent).toContain("Include archives with auto-clear");
  const [auto, exclude, archive, include] = card.querySelectorAll<HTMLInputElement>('input[type="checkbox"]');
  const select = card.querySelector("select")!;
  expect([auto.checked, exclude.checked, archive.checked, select.value]).toEqual([true, true, true, "0"]);
  expect([...select.options].map((o) => [o.value, o.text])).toEqual([["0", "Off"], ["1", "1 day"], ["7", "1 week"], ["30", "1 month"], ["90", "3 months"]]);
  await act(async () => auto.click());
  await act(async () => exclude.click());
  await act(async () => archive.click());
  expect(include.checked).toBe(false);
  await act(async () => include.click());
  act(() => {
    select.value = "30";
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
  const saved = { debugLogEnabled: true, debugShowPasswords: false, chatlogAutoExportOnClear: false, chatlogExcludeAnnounces: false, chatlogArchivePruned: false, chatRetentionDays: 30, chatRetentionIncludeArchives: true };
  vi.mocked(fetch).mockResolvedValueOnce(Response.json({ ...state.settings, ...saved, chatRetentionDays: 14 }));
  await click("Save");
  expect(lastPayload("/settings")).toMatchObject(saved);
  expect(host.textContent).toContain("Debug trace log is active — writing to /cases/debug-2026-12-24_155100.txt");
  expect(include.checked).toBe(true);
  // A value set through the API stays selectable.
  expect(select.selectedOptions[0].text).toBe("14 days");
});

it("saves the pack snapshot schedule", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  setState({ view: "settings", nickServModal: null, firstRunOpen: false, settings: state.settings as never });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const card = [...host.querySelectorAll("section")].find((s) => s.querySelector("h3")?.textContent === "Pack index")!;
  const toggle = card.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
  const time = card.querySelector<HTMLInputElement>('input[type="time"]')!;
  const saves = () => calls.filter((c) => /^(PATCH|PUT) .*\/settings$/.test(c)).length;
  expect([toggle.checked, time.value, time.disabled]).toEqual([true, "04:10", false]);
  // Clearing the field in the browser leaves it empty.
  typeValue(time, "");
  await click("Save");
  expect(host.textContent).toContain("Enter a snapshot time from 00:00 to 23:59.");
  expect(saves()).toBe(0);
  typeValue(time, "23:45");
  await act(async () => toggle.click());
  expect(time.disabled).toBe(true);
  const saved = { packSnapshotEnabled: false, packSnapshotTime: "23:45" };
  vi.mocked(fetch).mockResolvedValueOnce(Response.json({ ...state.settings, ...saved }));
  await click("Save");
  expect(lastPayload("/settings")).toMatchObject(saved);
  expect([toggle.checked, time.value, time.disabled]).toEqual([false, "23:45", true]);
});

it("saves the age limit for unannounced packs", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  setState({ view: "settings", nickServModal: null, firstRunOpen: false, settings: state.settings as never });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const label = [...host.querySelectorAll("label")].find((l) => l.textContent?.startsWith("Remove unannounced packs after"))!;
  const select = label.querySelector("select")!;
  const time = host.querySelector<HTMLInputElement>('input[type="time"]')!;
  const options = () => [...select.options].map((o) => [o.value, o.text]);
  const standard = [["0", "Off (default)"], ["30", "30 days"], ["60", "60 days"], ["90", "90 days"]];
  expect(select.value).toBe("0");
  expect(options()).toEqual(standard);
  const save = async (days: number, saved = days) => {
    act(() => {
      select.value = String(days);
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
    vi.mocked(fetch).mockResolvedValueOnce(Response.json({ ...state.settings, packSnapshotEnabled: false, packMaxAgeDays: saved }));
    await click("Save");
    expect(lastPayload("/settings")).toMatchObject({ packMaxAgeDays: days });
    expect(select.value).toBe(String(saved));
  };
  await save(30);
  // The time still matters without snapshots.
  expect(time.disabled).toBe(false);
  await save(60);
  await save(90);
  // A value set through the API stays selectable.
  await save(0, 45);
  expect(options()).toEqual([...standard, ["45", "45 days"]]);
});

const ROW = 20;
const VIEWPORT = 100;
/** happy-dom has no layout: every child of the message log is one 20px row in a 100px viewport. */
function fakeLayout() {
  const proto = HTMLElement.prototype;
  const tops = new WeakMap<Element, number>();
  const visible = (el: Element) => !el.closest(".hidden");
  const height = (el: Element) => (visible(el) ? el.children.length * ROW : 0);
  const props: PropertyDescriptorMap = {
    scrollHeight: { configurable: true, get(this: Element) { return height(this); } },
    clientHeight: { configurable: true, get(this: Element) { return visible(this) ? VIEWPORT : 0; } },
    scrollTop: {
      configurable: true,
      get(this: Element) { return Math.min(tops.get(this) ?? 0, Math.max(0, height(this) - VIEWPORT)); },
      set(this: Element, v: number) { tops.set(this, Math.max(0, Math.min(v, height(this) - VIEWPORT))); },
    },
    scrollTo: {
      configurable: true,
      value(this: Element, o: ScrollToOptions) {
        this.scrollTop = o.top!;
        this.dispatchEvent(new Event("scroll"));
      },
    },
    getBoundingClientRect: {
      configurable: true,
      value(this: Element) {
        const log = this.parentElement;
        const row = this.matches("[data-unread-marker], [data-message-id], [data-newer-archive]") ? [...log!.children].indexOf(this) : 0;
        const top = row ? row * ROW - log!.scrollTop : 0;
        return { top, bottom: top + ROW } as DOMRect;
      },
    },
  };
  const saved = Object.keys(props).map((k) => [k, Object.getOwnPropertyDescriptor(proto, k)] as const);
  Object.defineProperties(proto, props);
  onTestFinished(() => {
    for (const [k, d] of saved) {
      if (d) Object.defineProperty(proto, k, d);
      else delete (proto as unknown as Record<string, unknown>)[k];
    }
  });
}

/** Mounts the app in *status with a message server that pages like the real one. */
async function mountForScroll(autoScroll: boolean) {
  fakeLayout();
  const { App } = await import("./App");
  const store = await import("./lib/store");
  const rows: Record<string, Message[]> = { "#chat": Array.from({ length: 30 }, (_, i) => msg(i + 1, { text: `m${i + 1}` })) };
  const base = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation(async (url, init) => {
    const res = await base(url, init);
    if (!String(url).includes("/messages")) return res;
    const q = new URL(String(url), "http://x").searchParams;
    const before = Number(q.get("before") ?? Infinity);
    return Response.json((rows[q.get("target")!] ?? []).filter((m) => m.id < before).slice(-100));
  });
  store.setState({
    view: "chat", active: { networkId: "n1", target: "*status" }, messages: {}, history: {}, muted: {}, toasts: [],
    lastReadIds: {}, visitReadMarker: null, nickServModal: null, firstRunOpen: false, archive: {}, archiveBookmarks: {},
  });
  store.setPrefs({ autoScroll, hideAnnounces: false, showEvents: true });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const open = async (target: string) => {
    await act(async () => store.openBuffer("n1", target));
    await flush();
  };
  const receive = (from: number, to = from) => act(() => {
    for (let id = from; id <= to; id++) {
      const m = msg(id, { text: `m${id}` });
      rows["#chat"].push(m);
      store.handleEvent({ type: "message", data: m });
    }
  });
  const log = () => host.querySelector<HTMLElement>(".overflow-x-hidden.py-2")!;
  const fromBottom = () => log().scrollHeight - log().scrollTop - VIEWPORT;
  const scroll = (top: number) => act(() => log().scrollTo({ top }));
  const divider = () => host.querySelector("[data-unread-marker]");
  const jump = () => host.querySelector<HTMLButtonElement>('header button[aria-label="Jump to last unread"]');
  const toggle = () => host.querySelector<HTMLButtonElement>('header button[aria-label="Auto-scroll to latest"]')!;
  /** Where the divider shows inside the viewport. */
  const dividerTop = () => [...log().children].indexOf(divider()!) * ROW - log().scrollTop;
  return { store, rows, open, receive, log, fromBottom, scroll, divider, jump, toggle, dividerTop };
}

it("toggles and syncs auto-scroll, and jumps to the bottom when it is turned on", async () => {
  const { store, open, scroll, fromBottom, toggle } = await mountForScroll(true);
  await open("#chat");
  expect(toggle().getAttribute("aria-pressed")).toBe("true");
  expect(toggle().title).toBe("Auto-scroll to latest: On — click to pause auto-scroll");
  await act(async () => toggle().click());
  expect(lastPayload("/ui-prefs")).toEqual({ autoScroll: false });
  expect(JSON.parse(localStorage.getItem("webircchat.prefs")!).autoScroll).toBe(false);
  expect(toggle().getAttribute("aria-pressed")).toBe("false");
  expect(toggle().title).toBe("Auto-scroll to latest: Off — click to auto-scroll on switch and new messages");
  scroll(0);
  await act(async () => toggle().click());
  expect(lastPayload("/ui-prefs")).toEqual({ autoScroll: true });
  expect(fromBottom()).toBe(0);

  const { DEFAULT_UI_PREFS } = await import("@webircchat/shared");
  act(() => store.handleEvent({ type: "ui_prefs_update", data: { ...DEFAULT_UI_PREFS, autoScroll: false } }));
  expect(toggle().getAttribute("aria-pressed")).toBe("false");
});

it("marks where the last visit ended, jumps there and resets the marker on every visit", async () => {
  const { store, open, receive, divider, jump, dividerTop, fromBottom } = await mountForScroll(true);
  const key = "n1\n#chat";
  const saved = () => JSON.parse(localStorage.getItem("webircchat:lastReadIds")!)[key];
  await open("#chat");
  expect(divider()).toBeNull();
  expect(jump()).toBeNull();
  await open("*status");
  expect(saved()).toBe(30);
  receive(31, 40);
  await open("#chat");
  expect(divider()!.textContent).toBe("New since last visit");
  expect(divider()!.previousElementSibling!.textContent).toContain("m30");
  expect(divider()!.nextElementSibling!.textContent).toContain("m31");
  expect(fromBottom()).toBe(0);
  await act(async () => jump()!.click());
  expect(dividerTop()).toBe(40);

  // The marker stays fixed during the visit, also when the open buffer is opened again.
  receive(41);
  await open("#chat");
  expect(divider()!.nextElementSibling!.textContent).toContain("m31");
  expect(dividerTop()).toBe(40);

  // Nothing new on the next visit.
  await open("*status");
  expect(saved()).toBe(41);
  await open("#chat");
  expect(divider()).toBeNull();
  expect(jump()).toBeNull();

  // Leaving for another view ends the visit too.
  await act(async () => store.setView("downloads"));
  receive(42, 60);
  await act(async () => store.setView("chat"));
  expect(divider()!.nextElementSibling!.textContent).toContain("m42");
  expect(fromBottom()).toBe(0);

  window.dispatchEvent(new Event("beforeunload"));
  expect(saved()).toBe(60);
  act(() => store.handleEvent({ type: "cleared", data: { networkId: "n1", target: "#chat" } }));
  expect(saved()).toBeUndefined();
  expect(store.getState().visitReadMarker).toBeNull();
  expect(divider()).toBeNull();
});

it("keeps search replies and Queue buttons visible in history and live chat while hiding announces", async () => {
  const { store, open, rows, log } = await mountForScroll(true);
  const result = (id: number) => msg(id, {
    fromNick: "XDCC-SEARCH", text: "1) Mortal Kombat - /msg windoxDCC xdcc send #" + id,
    isSearchReply: true, detectedPacks: [{ bot: "windoxDCC", packNumber: id }],
  });
  rows["#chat"] = [result(22416)];
  act(() => store.setPrefs({ hideAnnounces: true }));
  await open("#chat");
  act(() => {
    for (const data of [
      result(22417),
      { ...result(22418), isSearchReply: false, text: "NEW MOVIE: Chainsaw Man" },
      msg(22419, { fromNick: "zoe81", text: "!s another search" }),
      { ...result(22420), isSearchReply: false },
    ]) store.handleEvent({ type: "message", data });
  });
  const buttons = [...log().querySelectorAll("button")].filter((b) => b.textContent?.includes("Queue #"));
  expect(buttons.map((b) => b.textContent?.split("·")[0])).toEqual(["Queue #22416", "Queue #22417"]);
  expect(buttons.every((b) => !b.disabled)).toBe(true);
  expect(log().textContent).not.toContain("Chainsaw Man");
  expect(log().textContent).toContain("!s another search");
});

it("keeps visible history through a full cache of hidden live announcements", async () => {
  const { store, open, rows, log } = await mountForScroll(true);
  rows["#chat"] = [msg(1, { text: "still visible" })];
  act(() => store.setPrefs({ hideAnnounces: true }));
  await open("#chat");
  const count = calls.filter((c) => c.includes("/messages")).length;
  act(() => {
    for (let id = 2; id <= 1502; id++) {
      store.handleEvent({ type: "message", data: msg(id, { text: "250 packs offered" }) });
    }
  });
  expect(log().textContent).toContain("still visible");
  expect(log().textContent).not.toContain("packs offered");
  expect(calls.filter((c) => c.includes("/messages"))).toHaveLength(count);
});

it("reloads visible history on filter changes and ignores stale pages", async () => {
  const { store, open, rows, log } = await mountForScroll(true);
  const key = "n1\n#chat";
  const queries = () => calls.filter((c) => c.includes("/messages?target=%23chat"));
  rows["#chat"] = [msg(1, { text: "buried message" })];
  act(() => store.setPrefs({ hideAnnounces: true, showEvents: false }));
  await open("#chat");
  expect(queries().at(-1)).toContain("hideAnnounces=1&hideEvents=1");
  expect(log().textContent).toContain("buried message");
  expect(log().textContent).not.toContain("Load older messages");

  let respond!: (r: Response) => void;
  vi.mocked(fetch).mockReturnValueOnce(new Promise<Response>((r) => (respond = r)));
  let pending!: Promise<void>;
  act(() => { pending = store.loadHistory("n1", "#chat", true); });
  rows["#chat"] = Array.from({ length: 150 }, (_, i) => msg(i + 2, { text: "250 packs offered" }));
  await act(async () => store.setPrefs({ hideAnnounces: false, showEvents: true }));
  expect(queries().at(-1)).toMatch(/target=%23chat&limit=100$/);
  expect(log().textContent).toContain("250 packs offered");
  await act(async () => {
    respond(Response.json([msg(1, { text: "stale page" })]));
    await pending;
  });
  expect(store.getState().messages[key][0].id).toBe(52);
  await act(async () => store.loadHistory("n1", "#chat", true));
  expect(queries().at(-1)).toContain("before=52");
  expect(store.getState().messages[key]).toHaveLength(150);
});

it("loads older pages to find the last unread message, five at most", async () => {
  const { store, rows, open, divider, jump, dividerTop } = await mountForScroll(true);
  rows["#chat"] = Array.from({ length: 900 }, (_, i) => msg(i + 1, { text: `m${i + 1}.` }));
  store.setState({ lastReadIds: { "n1\n#chat": 650 } });
  const pages = () => calls.filter((c) => c.includes("before=")).length;
  await open("#chat");
  await act(async () => jump()!.click());
  await flush();
  expect(pages()).toBe(2);
  expect(divider()!.nextElementSibling!.textContent).toContain("m651.");
  expect(dividerTop()).toBe(40);

  await open("*status");
  store.setState({ lastReadIds: { "n1\n#chat": 5 }, messages: {}, history: {} });
  await open("#chat");
  calls.length = 0;
  await act(async () => jump()!.click());
  await flush();
  expect(pages()).toBe(5);
  expect(divider()!.nextElementSibling!.textContent).toContain("m301.");
});

it("starts at the bottom after the first history load and follows until scrolled up", async () => {
  const { store, open, receive, scroll, log, fromBottom } = await mountForScroll(true);
  // A live message arrives before the buffer is first opened, so history is prepended to it.
  receive(31);
  let respond!: () => void;
  const base = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation(async (url, init) => {
    if (String(url).includes("/messages")) await new Promise<void>((r) => (respond = r));
    return base(url, init);
  });
  await open("#chat");
  expect(store.getState().messages["n1\n#chat"]).toHaveLength(1);
  await act(async () => respond());
  await flush();
  expect(log().textContent).toContain("m1");
  expect(log().scrollTop).toBeGreaterThan(0);
  expect(fromBottom()).toBe(0);
  receive(32);
  expect(fromBottom()).toBe(0);

  scroll(100);
  receive(33, 34);
  expect(log().scrollTop).toBe(100);
  expect(host.textContent).toContain("2 new — Jump to latest");
  await click("2 new — Jump to latest");
  receive(35);
  expect(fromBottom()).toBe(0);
});

it("opens at the unread divider and never follows while auto-scroll is off", async () => {
  const { open, receive, log, fromBottom, dividerTop } = await mountForScroll(false);
  await open("#chat");
  expect(fromBottom()).toBe(0); // nothing unread
  const top = log().scrollTop;
  receive(31);
  receive(32);
  expect(log().scrollTop).toBe(top);
  expect(host.textContent).toContain("2 new — Jump to latest");

  await open("*status");
  receive(33, 50);
  await open("#chat");
  expect(dividerTop()).toBe(40);
  const reading = log().scrollTop;
  receive(51);
  expect(log().scrollTop).toBe(reading);
  expect(host.textContent).toContain("1 new — Jump to latest");
});

/** Adds archives to mountForScroll. Files are listed from new to old, starting with the text archive. */
async function mountWithArchives(sizes: number[], saved = 30) {
  const m = await mountForScroll(true);
  const line = (index: number, i: number, over: Partial<Message> = {}) =>
    msg(1, { id: i - (index + 1) * 2 ** 40, text: `f${index}-${i}.`, timestamp: 1_600_000_000_000 - index * 1e8 + i * 1000, ...over });
  const server = {
    files: sizes.map((size, index) => Array.from({ length: size }, (_, i) => line(index, i))),
    generation: 1,
    fail: false,
    wait: undefined as Promise<void> | undefined,
  };
  m.rows["#chat"] = Array.from({ length: saved }, (_, i) => msg(i + 1, { text: `m${i + 1}.` }));
  const base = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation(async (url, init) => {
    if (!String(url).includes("/archive/") || String(url).endsWith("/unload")) return base(url, init);
    calls.push(`GET ${url}`);
    const q = new URL(String(url), "http://x").searchParams;
    if (q.get("target") !== "#chat") return Response.json({ hasTxt: false, txtBytes: 0, deepArchives: [] });
    if (String(url).includes("/archive/info")) {
      return Response.json({
        hasTxt: server.files[0].length > 0,
        txtBytes: server.files[0].length,
        deepArchives: server.files.slice(1).map((f, i) => ({ index: i + 1, name: `#chat.${i + 1}.gz`, bytes: f.length })),
      });
    }
    await server.wait;
    if (server.fail) return Response.json({ error: "disk error" }, { status: 400 });
    const index = q.get("tier") === "gz" ? Number(q.get("index")) : 0;
    const all = server.files[index];
    const end = Math.max(0, all.length - Number(q.get("offset")));
    const start = Math.max(0, end - Number(q.get("limit")));
    return Response.json({
      messages: all.slice(start, end), hasMore: start > 0, nextOffset: all.length - start, totalLines: all.length,
      label: index ? `#chat.${index}.gz` : "#chat.txt", generation: server.generation,
    });
  });
  const pages = () => calls.filter((c) => c.includes("/archive/messages")).map((c) => {
    const q = new URL(c.slice(4), "http://x").searchParams;
    return `${q.get("tier")}${q.get("index") ?? ""}@${q.get("offset")}`;
  });
  const button = () => [...m.log().querySelectorAll("button")].find((b) => /archive|older/i.test(b.textContent!))?.textContent?.trim();
  const press = async () => {
    await click(button()!);
    await flush();
  };
  const top = async () => {
    m.scroll(0);
    await flush();
  };
  const dividers = () => [...m.log().querySelectorAll("[data-archive-divider]")].map((d) =>
    `${d.previousElementSibling!.querySelector(".msg-text")!.textContent!.split(" ").at(-1)}|${d.textContent}`);
  /** The first row that is fully inside the viewport. */
  const firstShown = () => m.log().children[Math.ceil(m.log().scrollTop / ROW)].textContent;
  const list = () => m.store.getState().messages["n1\n#chat"];
  return { ...m, server, line, pages, button, press, top, dividers, firstShown, list };
}

it("loads the text archive and each deep archive after one confirmation, then scrolls on", async () => {
  const { open, pages, button, press, top, dividers, list, log, scroll, firstShown } = await mountWithArchives([250, 150, 5], 150);
  await open("#chat");
  // Nothing is looked up before the saved history is complete.
  expect(calls.some((c) => c.includes("target=%23chat") && c.includes("/archive/"))).toBe(false);
  expect(button()).toBe("Load older messages");
  await press();
  expect(button()).toBe("Load from text archive (.txt) — Caution: slower");
  await top();
  expect(pages()).toEqual([]);

  scroll(20);
  const reading = firstShown();
  await press();
  expect(pages()).toEqual(["txt@0"]);
  expect(list()).toHaveLength(250);
  expect(firstShown()).toBe(reading);
  expect(dividers()).toEqual(["f0-249.|Text Archive (.txt)"]);
  expect(button()).toBeUndefined();
  scroll(120);
  await flush();
  expect(pages()).toHaveLength(1);
  scroll(119);
  await flush();
  expect(pages()).toEqual(["txt@0", "txt@100"]);
  expect(log().scrollTop).toBe(119 + 100 * ROW);
  await top();
  expect(pages()).toEqual(["txt@0", "txt@100", "txt@200"]);
  expect(list()).toHaveLength(400);

  await top();
  expect(pages()).toHaveLength(3);
  expect(button()).toBe("Load from deep archive (.1.gz) — Caution: slower (decompressing older logs)");
  await press();
  expect(pages().at(-1)).toBe("gz1@0");
  expect(button()).toBeUndefined();
  await top();
  expect(pages().at(-1)).toBe("gz1@100");
  await top();
  expect(pages()).toHaveLength(5);
  expect(button()).toBe("Load next deep archive (.2.gz) — Caution: slower");
  await press();
  expect(pages().at(-1)).toBe("gz2@0");
  expect(button()).toBeUndefined();
  expect(log().textContent).toContain("— beginning of history —");
  expect(dividers()).toEqual(["f2-4.|Deep Archive (.2.gz)", "f1-149.|Deep Archive (.1.gz)", "f0-249.|Text Archive (.txt)"]);
  expect(list()).toHaveLength(555);
  expect(list().every((m, i) => !i || m.id > list()[i - 1].id)).toBe(true);
});

it("starts with the deep archive when there is no text archive", async () => {
  const { open, button, press, dividers } = await mountWithArchives([0, 3]);
  await open("#chat");
  expect(button()).toContain("Load from deep archive (.1.gz) — Caution: slower");
  await press();
  expect(dividers()).toEqual(["f1-2.|Deep Archive (.1.gz)"]);
  expect(button()).toBeUndefined();
});

it("closes the archives when the chat is cleared, filtered or reconnected", async () => {
  const { store, open, button, press, list } = await mountWithArchives([5]);
  const confirm = "Load from text archive (.txt) — Caution: slower";
  const unlocked = async () => {
    expect(button()).toBe(confirm);
    await press();
    expect(list()[0].id).toBeLessThan(0);
  };
  await open("#chat");
  await unlocked();
  await act(async () => store.setPrefs({ hideAnnounces: true }));
  await flush();
  expect(list()).toHaveLength(30);
  await unlocked();
  act(() => store.handleEvent({ type: "init_state", data: { ...state, uiPrefs: undefined as never } }));
  expect(list()).toHaveLength(30);
  await flush();
  await unlocked();
  act(() => store.handleEvent({ type: "cleared", data: { networkId: "n1", target: "#chat" } }));
  expect(list()).toEqual([]);
  await flush();
  await unlocked();
  await open("*status");
  expect(JSON.parse(localStorage.getItem("webircchat:lastReadIds")!)["n1\n#chat"]).toBeUndefined();
});

it("skips archived lines that are hidden or already shown", async () => {
  const { store, open, press, server, line, pages, list, button } = await mountWithArchives([0]);
  server.files[0] = [
    line(0, 0, { text: "wanted" }),
    ...Array.from({ length: 300 }, (_, i) => line(0, i + 1, { type: "join" as const, text: "join" })),
    // These were pruned after the client had loaded them.
    line(0, 301, { text: "m1.", timestamp: msg(1, {}).timestamp }),
    line(0, 302, { text: "m2.", timestamp: msg(2, {}).timestamp }),
  ];
  act(() => store.setPrefs({ showEvents: false }));
  await open("#chat");
  await press();
  expect(pages()).toEqual(["txt@0", "txt@100"]);
  expect(list().filter((m) => m.id < 0).map((m) => m.text)).toEqual(["wanted"]);
  expect(button()).toBeUndefined();
});

it("keeps archived rows and the position when messages arrive or move to the archive", async () => {
  const { open, press, top, server, line, list, receive, log, scroll, firstShown, fromBottom } = await mountWithArchives([250]);
  await open("#chat");
  await press();
  // New lines shift the offsets.
  server.files[0].push(...Array.from({ length: 30 }, (_, i) => line(0, 250 + i, { text: `m${i + 1}.`, timestamp: msg(i + 1, {}).timestamp })));
  let release!: () => void;
  server.wait = new Promise((r) => (release = r));
  scroll(100);
  expect(log().textContent).toContain("Loading archive…");
  scroll(60);
  receive(31, 33);
  const reading = firstShown();
  await act(async () => release());
  await flush();
  expect(firstShown()).toBe(reading);
  await top();
  await top();
  expect(list()).toHaveLength(283);
  expect(new Set(list().map((m) => m.text)).size).toBe(283);
  receive(34, 1600);
  expect(list()).toHaveLength(1850);
  expect(fromBottom()).toBeGreaterThan(0);
}, 30_000);

it("does not leave a gap between a long saved history and the archive", async () => {
  const { store, open, press, button, list, receive } = await mountWithArchives([5], 2050);
  await open("#chat");
  while (button() === "Load older messages") await press();
  expect(list()).toHaveLength(2050);
  receive(2051);
  expect(list()).toHaveLength(2051);
  await press();
  expect(list()).toHaveLength(2056);
  // In the background only the newest messages stay, and the rest can be loaded again.
  await open("*status");
  receive(2052);
  expect(list()).toHaveLength(1500);
  expect(store.getState().history["n1\n#chat"].more).toBe(true);
  expect(store.getState().archive["n1\n#chat"]).toBeUndefined();
}, 30_000);

it("retries a failed archive page on request and starts over after a rotation", async () => {
  const { open, press, top, server, pages, button, list } = await mountWithArchives([250]);
  await open("#chat");
  server.fail = true;
  await press();
  expect(host.textContent).toContain("disk error");
  expect(button()).toBe("Load from text archive (.txt) — Caution: slower");
  server.fail = false;
  await press();
  server.fail = true;
  await top();
  await top();
  expect(pages()).toHaveLength(3);
  expect(button()).toBe("Retry loading archive");
  server.fail = false;
  await press();
  expect(list()).toHaveLength(230);

  server.files = [[], ...server.files];
  server.generation = 2;
  await top();
  expect(host.textContent).toContain("The archive files were rotated");
  expect(list()).toHaveLength(30);
  expect(button()).toContain("Load from deep archive (.1.gz)");
});

/** Mounts the app on a fresh connection, with fake timers and a switchable server. */
async function mountForOffline(up = true) {
  const { App } = await import("./App");
  const store = await import("./lib/store");
  store.stopConnection();
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  onTestFinished(() => {
    store.stopConnection();
    vi.useRealTimers();
  });
  const server = { up, history };
  const base = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation(async (url, init) => {
    const res = await base(url, init);
    if (!server.up) return new Response("Bad Gateway", { status: 502 });
    return String(url).includes("/messages") ? Response.json(server.history) : res;
  });
  store.setState({
    ready: false, authRequired: false, offline: false, offlineReason: null, offlineChecking: false,
    view: "chat", active: { networkId: "n1", target: "#chat" }, messages: {}, history: {}, channelListCache: {},
    toasts: [], nickServModal: null, firstRunOpen: false, channelList: null,
  });
  FakeWS.last = null;
  const wait = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
  const emit = (event: unknown) => act(async () => FakeWS.last!.onmessage!({ data: JSON.stringify(event) }));
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await wait(50);
  return { store, server, wait, emit };
}
const health = "GET /healthz";

it("stays calm while the server is stopped and reloads stale messages afterwards", async () => {
  const { store, server, wait, emit } = await mountForOffline();
  await emit({ type: "init_state", data: state });
  await wait(50);
  expect(host.textContent).toContain("hello");
  store.setState({ channelListCache: { n1: [] } });

  const old = FakeWS.last!;
  server.up = false;
  calls.length = 0;
  await emit({ type: "server_shutdown", data: { reason: "Server shutting down" } });
  await act(async () => old.onclose!({ code: 1001 }));
  expect(old.readyState).toBe(3);
  expect(host.textContent).toContain("WebIRCChat is offline (server stopped) — checking again every 10s…");
  expect(document.title).toBe("(offline) webircchat");

  // Opening another buffer, reading and changing preferences send nothing.
  await act(async () => {
    store.openBuffer("n1", "*status");
    store.markRead("n1", "#chat");
    store.setPrefs({ monospace: false });
    await store.loadHistory("n1", "#chat", true);
  });
  await wait(9_900);
  expect(calls).toEqual([]);
  await wait(200);
  expect(calls).toEqual([health]);
  await wait(20_000);
  expect(calls).toEqual([health, health, health]);
  expect(store.getState().toasts).toEqual([]);
  expect(FakeWS.last).toBe(old);

  server.up = true;
  server.history = [msg(50, { target: "*status", text: "fresh after restart" })];
  await wait(10_000);
  expect(FakeWS.last).not.toBe(old);
  expect(calls).toEqual([health, health, health, health]);
  await emit({ type: "init_state", data: state });
  await wait(50);
  expect(store.getState()).toMatchObject({ offline: false, offlineReason: null, offlineChecking: false, channelListCache: {} });
  // The buffer first opened while offline loads now, and the old one is gone.
  expect(host.textContent).toContain("fresh after restart");
  expect(Object.keys(store.getState().messages)).toEqual(["n1\n*status"]);
  expect(Object.keys(store.getState().history)).toEqual(["n1\n*status"]);
  expect(host.textContent).not.toContain("WebIRCChat is offline");
  expect(document.title).not.toContain("offline");

  // Later snapshots on the same connection keep the cache.
  act(() => store.setState((s) => ({ messages: { ...s.messages, "n1\n#other": history } })));
  await emit({ type: "init_state", data: state });
  expect(store.getState().messages["n1\n#other"]).toBe(history);
});

it("reloads the open buffer and drops a response from before the restart", async () => {
  const { store, server, wait, emit } = await mountForOffline();
  await emit({ type: "init_state", data: state });
  await wait(50);
  let respond!: (r: Response) => void;
  vi.mocked(fetch).mockReturnValueOnce(new Promise<Response>((r) => (respond = r)));
  const loading = store.loadHistory("n1", "#chat", true);
  await act(async () => FakeWS.last!.onclose!({ code: 1001 }));
  expect(store.getState().offlineReason).toBe("shutdown");
  server.history = [msg(60, { text: "new log" })];
  await wait(10_050);
  await emit({ type: "init_state", data: state });
  await wait(50);
  await act(async () => {
    respond(Response.json(history));
    await loading;
  });
  expect(store.getState().messages["n1\n#chat"].map((m) => m.text)).toEqual(["new log"]);
});

it("checks at once on Retry now and restarts the 10 second timer", async () => {
  const { store, server, wait } = await mountForOffline();
  server.up = false;
  calls.length = 0;
  await act(async () => FakeWS.last!.onclose!({ code: 1006 }));
  await wait(0);
  expect(calls).toEqual([health]);
  expect(host.textContent).toContain("WebIRCChat is offline — checking again every 10s…");

  await wait(6_000);
  let respond!: (r: Response) => void;
  vi.mocked(fetch).mockReturnValueOnce(new Promise<Response>((r) => (respond = r)));
  await click("Retry now");
  const button = [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Retry now")!;
  expect(button.disabled).toBe(true);
  await act(async () => respond(new Response("", { status: 502 })));
  expect(button.disabled).toBe(false);
  await wait(9_900);
  expect(calls).toEqual([health]);
  await wait(200);
  expect(calls).toEqual([health, health]);

  const old = FakeWS.last;
  server.up = true;
  await click("Retry now");
  await wait(0);
  expect(calls).toEqual([health, health, health]);
  expect(FakeWS.last).not.toBe(old);
  expect(store.getState().toasts).toEqual([]);
});

it("does not hammer a reachable server that keeps refusing the WebSocket", async () => {
  const { store, wait } = await mountForOffline();
  calls.length = 0;
  const first = FakeWS.last!;
  await act(async () => first.onclose!({ code: 1006 }));
  await wait(1_050);
  expect(calls).toEqual([health, "GET /api/state"]);
  const second = FakeWS.last!;
  expect(second).not.toBe(first);
  await act(async () => second.onclose!({ code: 1006 }));
  await wait(9_000);
  expect(FakeWS.last).toBe(second);
  await wait(1_050);
  expect(FakeWS.last).not.toBe(second);
  expect(store.getState().offline).toBe(false);
});

it("shows the login after a restart that rejects the saved password", async () => {
  const { store, wait } = await mountForOffline();
  const base = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation(async (url, init) =>
    String(url).endsWith("/api/state") ? Response.json({ usernameRequired: false }, { status: 401 }) : base(url, init),
  );
  await act(async () => FakeWS.last!.onclose!({ code: 1006 }));
  await wait(0);
  expect(store.getState()).toMatchObject({ authRequired: true, offline: false });
  calls.length = 0;
  await wait(30_000);
  expect(calls).toEqual([]);
});

it("waits on the connecting screen when the server is offline at page load", async () => {
  const { store, server, wait } = await mountForOffline(false);
  expect(host.textContent).toContain("WebIRCChat is offline — checking again every 10s…");
  expect(document.title).toBe("(offline) webircchat");
  expect(calls).toEqual(["GET /api/state"]);
  await wait(10_000);
  expect(calls).toEqual(["GET /api/state", health]);
  expect(store.getState().toasts).toEqual([]);
  server.up = true;
  await wait(10_050);
  expect(host.textContent).toContain("Sample");
  expect(host.textContent).toContain("hello");
  expect(host.textContent).not.toContain("WebIRCChat is offline");
  expect(FakeWS.last).not.toBeNull();
});

const unloadLabel = "Unload archive & jump to latest";
const unloadRequest = "POST /api/networks/n1/archive/unload";

it("counts live arrivals while reading and unloads just the archive before returning to latest", async () => {
  const { open, press, scroll, receive, list, log, fromBottom, store } = await mountWithArchives([25]);
  await open("#chat");
  await press();
  scroll(160);
  receive(31, 33);
  expect(log().textContent).toContain("f0-5.");
  await click(`3 new — ${unloadLabel}`);
  expect(fromBottom()).toBe(0);
  expect(log().textContent).not.toContain("f0-5.");
  expect(list().map((m) => m.id)).toEqual(Array.from({ length: 33 }, (_, i) => i + 1));
  expect(store.getState().archive["n1\n#chat"]?.opened ?? []).toEqual([]);
  expect(calls).toContain(unloadRequest);
  expect(lastPayload("/archive/unload")).toEqual({ target: "#chat" });
});

it("returns to the first visible recent message and releases archives with a live bookmark", async () => {
  const { open, press, scroll, log, firstShown, fromBottom, store } = await mountWithArchives([25]);
  await open("#chat");
  await press();
  scroll(200);
  await click("Bookmark here");
  await click(unloadLabel);
  expect(calls).not.toContain(unloadRequest);
  scroll(200);
  const text = firstShown();
  await click("Bookmark here");
  const saved = JSON.parse(localStorage.getItem("webircchat:archiveBookmarks")!);
  expect(Object.keys(saved)).toEqual(["n1\n#chat"]);
  const mark = saved["n1\n#chat"];
  expect(mark).toMatchObject({ tier: "live", index: 0, offset: 0, label: "Recent chat" });
  expect(text).toContain(mark.preview);
  expect(calls.filter((c) => c === unloadRequest)).toHaveLength(1);
  await click("Jump to latest");
  expect(fromBottom()).toBe(0);
  await click("Bookmark");
  expect(firstShown()).toBe(text);
  expect(log().querySelector('[aria-label="Bookmarked message"]')?.parentElement?.dataset.messageId).toBe(String(mark.messageId));
  await press();
  await click(unloadLabel);
  expect(calls.filter((c) => c === unloadRequest)).toHaveLength(2);
  expect(store.getState().archiveBookmarks).toEqual(saved);
});

it("pages back to a recent bookmark and reports a missing message", async () => {
  const { open, store, firstShown, list } = await mountWithArchives([], 250);
  await open("#chat");
  const mark = { tier: "live" as const, index: 0, offset: 0, label: "Recent chat", messageId: 20, timestamp: 1, preview: "m20." };
  act(() => store.setArchiveBookmark("n1", "#chat", mark));
  expect(list()[0].id).toBe(151);
  await click("Bookmark");
  await flush();
  expect(firstShown()).toContain("m20.");
  act(() => store.setArchiveBookmark("n1", "#chat", { ...mark, messageId: 999 }));
  await click("Bookmark");
  expect(host.textContent).toContain("no longer available in recent chat");
});

it("replaces a chat's bookmark, keeps the file warm, and jumps directly into a deep archive", async () => {
  const { open, press, scroll, top, log, firstShown, pages, list, fromBottom, store } = await mountWithArchives([25, 350]);
  const stored = () => JSON.parse(localStorage.getItem("webircchat:archiveBookmarks")!);
  const header = () => host.querySelector<HTMLButtonElement>('header button[aria-label="Bookmark"]');
  await open("#chat");
  await press();
  scroll(200);
  await click("Bookmark here");
  expect(stored()["n1\n#chat"]).toMatchObject({ tier: "txt", index: 0, preview: "f0-8." });
  expect(host.textContent).toContain("Archive bookmark saved");
  await press();
  await top();
  scroll(440);
  expect(firstShown()).toContain("f1-170.");
  await click("Bookmark here");
  expect(Object.keys(stored())).toEqual(["n1\n#chat"]);
  expect(stored()["n1\n#chat"]).toMatchObject({ tier: "gz", index: 1, offset: 179, label: "#chat.1.gz", preview: "f1-170." });
  expect(header()?.title).toContain("f1-170.");
  await click(unloadLabel);
  expect(fromBottom()).toBe(0);
  expect(list()).toHaveLength(30);
  expect(calls).not.toContain(unloadRequest);
  await open("*status");
  expect(header()).toBeNull();
  await open("#chat");
  const count = pages().length;
  await click("Bookmark");
  await flush();
  expect(pages().slice(count)).toEqual(["gz1@129"]);
  expect(firstShown()).toContain("f1-170.");
  expect(log().querySelector('[aria-label="Bookmarked message"]')?.parentElement?.textContent).toContain("f1-170.");
  await top();
  expect(pages().at(-1)).toBe("gz1@229");
  const newer = log().querySelector("[data-newer-archive]")!;
  scroll([...log().children].indexOf(newer) * ROW - VIEWPORT);
  await flush();
  expect(pages().at(-1)).toBe("gz1@29");
  expect(list().filter((m) => m.id < 0).map((m) => m.text)).toEqual(Array.from({ length: 300 }, (_, i) => `f1-${21 + i}.`));
  await click(unloadLabel);
  expect(calls).not.toContain(unloadRequest);
  await act(async () => host.querySelector<HTMLButtonElement>('header button[aria-label="Clear bookmark"]')!.click());
  expect(header()).toBeNull();
  expect(stored()).toEqual({});
  expect(store.getState().archiveBookmarks).toEqual({});
  expect(calls.filter((c) => c === unloadRequest)).toHaveLength(1);
});

it("finds the bookmarked line after appends and ignores an archive page arriving after unload", async () => {
  const { open, press, scroll, server, line, firstShown, list, fromBottom } = await mountWithArchives([150]);
  await open("#chat");
  await press();
  scroll(440);
  await click("Bookmark here");
  await click(unloadLabel);
  server.files[0].push(...Array.from({ length: 120 }, (_, i) => line(0, i + 150)));
  await click("Bookmark");
  await flush();
  expect(firstShown()).toContain("f0-70.");
  let release!: () => void;
  server.wait = new Promise((r) => (release = r));
  scroll(0);
  await click(unloadLabel);
  await act(async () => release());
  expect(fromBottom()).toBe(0);
  expect(list().every((m) => m.id > 0)).toBe(true);
});

it("follows a rotated bookmark without paging through saved history and still jumps to unread", async () => {
  const { open, press, scroll, server, store, line, firstShown, jump, divider, list } = await mountWithArchives([25], 150);
  await open("#chat");
  await press();
  await press();
  scroll(200);
  await click("Bookmark here");
  await click(unloadLabel);
  await open("*status");
  store.setState({ history: {}, messages: {}, archive: {}, lastReadIds: { "n1\n#chat": 25 } });
  server.files = [[], server.files[0].map((m, i) => line(1, i, { text: m.text, timestamp: m.timestamp }))];
  server.generation++;
  await open("#chat");
  await click("Bookmark");
  await flush();
  expect(firstShown()).toContain("f0-8.");
  expect(list()[0].id).toBe(line(1, 0).id);
  expect(list().filter((m) => m.id > 0)).toHaveLength(100);
  expect(host.textContent).toContain("Some newer history is not loaded.");
  await act(async () => jump()!.click());
  await flush();
  expect(divider()?.nextElementSibling?.textContent).toContain("m26.");
  await act(async () => host.querySelector<HTMLButtonElement>('header button[aria-label="Clear bookmark"]')!.click());
  expect(calls).not.toContain(unloadRequest);
  await click(unloadLabel);
  expect(calls).toContain(unloadRequest);
});

it("offers Retry only for pack history rows", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  setState({ view: "downloads" });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  act(() => setState({ transfers: [
    { ...state.transfers[0], status: "failed", packNumber: 0 },
    { ...state.transfers[0], id: "pack", status: "cancelled", packNumber: 7 },
  ] }));
  const rows = [...host.querySelectorAll("li")];
  const direct = rows.find((row) => row.textContent?.includes("direct DCC"))!;
  expect(direct.textContent).not.toContain("Retry");
  expect(rows.find((row) => row.textContent?.includes("#7"))?.textContent).toContain("Retry");
});

it("shows an active debug alert as a blue Notice with Ack", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  setState({ view: "alerts" });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  act(() => setState({ alerts: [{
    id: "limit", key: "debug:limit", category: "debug", networkId: null, networkName: "", target: "",
    title: "Debug log limit reached", message: "Stopped", status: "active", count: 1,
    createdAt: 1, updatedAt: 1, resolvedAt: null, resolutionNote: null,
  }] }));
  const badge = [...host.querySelectorAll("span")].find((s) => s.textContent === "Notice");
  expect(badge?.className).toContain("text-sky");
  await click("Ack");
  expect(calls).toContain("POST /api/alerts/limit/ack");
});

const BANNER = ".:: #MOVIEGODS ::. The Only Existing XDCC Channel...";
const setRules = async (store: typeof import("./lib/store"), content: string, count: number) =>
  act(async () => store.handleEvent({ type: "custom_filters_update", data: { content, count } }));

it("toggles custom filters in the chat header and sidebar, and counts them only with rules", async () => {
  const { store, open, rows, log } = await mountForScroll(true);
  onTestFinished(() => act(() => store.setCustomFilters({ content: "", count: 0 })));
  act(() => store.setPrefs({ hideAnnounces: true, showEvents: false, hideCustomFilters: true }));
  rows["#chat"] = [
    msg(1, { text: "human" }),
    msg(2, { text: `\x02${BANNER.toLowerCase()}\x0f join`, fromNick: "Promo" }),
    msg(3, { text: BANNER, fromNick: "me" }),
    msg(4, { text: "short nick", fromNick: "!S" }),
  ];
  await open("#chat");
  const button = () => host.querySelector<HTMLButtonElement>('header button[aria-label="Channel filters"]')!;
  const item = (scope: string) => [...host.querySelectorAll<HTMLButtonElement>(`${scope} [aria-label="Channel filters"] [role="menuitemcheckbox"]`)]
    .find((b) => b.textContent!.includes("Hide custom filtered messages"))!;
  const lastQuery = () => calls.filter((c) => c.includes("/messages?target=%23chat")).at(-1);
  expect(button().textContent).toBe("2");
  expect(lastQuery()).not.toContain("hideFiltered");
  expect(log().textContent).toContain("Existing XDCC Channel... join".toLowerCase());

  await setRules(store, `${BANNER}\nnick:!s`, 2);
  expect(button().textContent).toBe("3");
  expect(lastQuery()).toContain("hideFiltered=1");
  expect(log().textContent).toContain("human");
  expect(log().textContent).toContain(BANNER); // the user's own message
  expect(log().textContent).not.toContain("channel... join");
  expect(log().textContent).not.toContain("short nick");
  const live = (id: number, over: Partial<Message>) => act(() => store.handleEvent({ type: "message", data: msg(id, over) }));
  live(5, { text: `new ${BANNER}` });
  live(6, { text: "still chatting" });
  expect(log().textContent).toContain("still chatting");
  expect(log().textContent).not.toContain(`new ${BANNER}`);

  await act(async () => button().click());
  expect(item("header").textContent).toContain("Matches rules in custom-filters.txt");
  expect(item("header").getAttribute("aria-checked")).toBe("true");
  rows["#chat"].push(msg(5, { text: `new ${BANNER}` }), msg(6, { text: "still chatting" }));
  await act(async () => item("header").click());
  expect(lastPayload("/ui-prefs")).toEqual({ hideCustomFilters: false });
  expect(button().textContent).toBe("2");
  expect(lastQuery()).not.toContain("hideFiltered");
  expect(log().textContent).toContain("short nick");
  expect(log().textContent).toContain(`new ${BANNER}`);

  await act(async () => host.querySelector<HTMLButtonElement>('aside button[aria-label="Options for chat"]')!.click());
  await act(async () => [...host.querySelectorAll<HTMLButtonElement>('[role="menu"] button')].find((b) => b.textContent?.trim() === "Filter")!.click());
  const sub = () => [...host.querySelectorAll<HTMLButtonElement>('[role="menuitemcheckbox"]')]
    .filter((b) => b.textContent?.trim() === "Hide custom filtered messages").at(-1)!;
  expect(sub().getAttribute("aria-checked")).toBe("false");
  await act(async () => sub().click());
  expect(sub().getAttribute("aria-checked")).toBe("true");
  expect(lastPayload("/ui-prefs")).toEqual({ hideCustomFilters: true });
  expect(log().textContent).not.toContain("short nick");

  // The native context menu of chat messages stays.
  const e = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
  log().querySelector("[data-message-id]")!.dispatchEvent(e);
  expect(e.defaultPrevented).toBe(false);
});

it("leaves custom-filtered messages out of unread counts without counting announces twice", async () => {
  const { visibleUnread } = await import("./lib/store");
  // 2 human, 3 announces of which 1 also matches a rule, and 4 other filtered messages.
  const b = { unread: 9, announceUnread: 3, filteredUnread: 4, filteredAnnounceUnread: 1 };
  expect(visibleUnread({ hideAnnounces: false, hideCustomFilters: false }, b)).toBe(9);
  expect(visibleUnread({ hideAnnounces: true, hideCustomFilters: false }, b)).toBe(6);
  expect(visibleUnread({ hideAnnounces: false, hideCustomFilters: true }, b)).toBe(4);
  expect(visibleUnread({ hideAnnounces: true, hideCustomFilters: true }, b)).toBe(2);
  expect(visibleUnread({ hideAnnounces: true, hideCustomFilters: true }, { unread: 1 })).toBe(1);

  const { store } = await mountForScroll(true);
  act(() => {
    store.setPrefs({ hideAnnounces: false, hideCustomFilters: true });
    store.handleEvent({ type: "channel_update", data: { ...buf("#chat", b), networkId: "n1" } });
  });
  expect(document.title).toBe("(4) webircchat");
  act(() => store.setPrefs({ hideCustomFilters: false }));
  expect(document.title).toBe("(9) webircchat");
  act(() => store.setPrefs({ hideCustomFilters: true }));
});

it("edits the custom channel filters in Settings and follows other tabs", async () => {
  const { App } = await import("./App");
  const store = await import("./lib/store");
  onTestFinished(() => store.setCustomFilters({ content: "", count: 0 }));
  const base = vi.mocked(fetch).getMockImplementation()!;
  let file = "";
  const path = "/config/custom-filters.txt";
  vi.mocked(fetch).mockImplementation(async (url, init) => {
    const res = await base(url, init);
    if (String(url).endsWith("/state")) return Response.json({ ...state, customFilters: { content: "nick:Bot", count: 1 } });
    if (!String(url).endsWith("/custom-filters")) return res;
    if (init?.method === "PUT") file = JSON.parse(String(init.body)).content;
    return Response.json({ content: file, count: file.split("\n").filter(Boolean).length, path });
  });
  store.setPrefs({ hideCustomFilters: true });
  store.setState({ view: "settings", firstRunOpen: false });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const box = () => host.querySelector<HTMLTextAreaElement>('textarea[aria-label="Custom channel filters"]')!;
  const card = () => [...host.querySelectorAll("span")].find((s) => s.textContent === "Custom channel filters")!.parentElement!;
  const save = () => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Save filters")!;
  expect(card().textContent).toContain("1 rule");
  expect(box()).toBeNull();
  const editor = card().parentElement!.parentElement!.parentElement!;
  await act(async () => editor.querySelector("button")!.click());
  expect(box().value).toBe("nick:Bot");
  expect(host.textContent).toContain(
    "One rule per line. Plain text matches any part of a channel message (3+ chars), !cmd (2+ chars, e.g. !s) matches a command at the start of a message, or nick: filters a sender (e.g. nick:SpamBot). Literal text — # and : work as-is.",
  );
  await setRules(store, "", 0);
  expect(card().textContent).toContain("0 rules");
  expect(box().value).toBe("");
  expect(save().disabled).toBe(true);

  const text = `${BANNER}\n# literal\n`;
  typeValue(box(), text);
  await setRules(store, "from another tab", 1); // must not discard the draft
  expect(box().value).toBe(text);
  await act(async () => save().click());
  await flush();
  expect(lastPayload("/custom-filters")).toEqual({ content: text });
  expect(card().textContent).toContain("2 rules");
  expect(store.getState().customFilters).toMatchObject({ content: text, count: 2 });
  expect(save().disabled).toBe(true);
  file = "edited by hand";
  await act(async () => [...editor.querySelectorAll("button")].find((b) => b.textContent?.includes("Reload from disk"))!.click());
  await flush();
  expect(box().value).toBe(file);

  const toggle = [...host.querySelectorAll("label")].find((l) => l.textContent?.includes("Hide custom filtered messages"))!.querySelector("input")!;
  expect(toggle.checked).toBe(true);
  await act(async () => toggle.click());
  expect(lastPayload("/ui-prefs")).toEqual({ hideCustomFilters: false });
  await act(async () => toggle.click());

  await click("Factory reset…");
  const dialog = host.querySelector('[role="dialog"]')!.textContent;
  expect(dialog).toContain("It keeps your downloads, presets.yml, request-rules.yml, extract-passwords.txt and custom-filters.txt.");
  expect(dialog).toContain("For a full reset, empty or delete those files yourself.");
});

it("toggles auto-closing of bot chats in the Downloads settings", async () => {
  const { App } = await import("./App");
  const { setState } = await import("./lib/store");
  setState({ view: "settings", nickServModal: null, firstRunOpen: false, settings: state.settings as never });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const label = [...host.querySelectorAll("label")].find((l) => l.textContent?.includes("Auto-close bot chats after completed transfer"))!;
  const toggle = label.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
  expect(toggle.closest("section, .rounded-xl")?.textContent).toContain("Delete source archive after successful extraction");
  expect([toggle.checked, toggle.disabled]).toEqual([true, false]);
  for (const autoCloseBotChats of [false, true]) {
    await act(async () => toggle.click());
    vi.mocked(fetch).mockResolvedValueOnce(Response.json({ ...state.settings, autoCloseBotChats }));
    await click("Save");
    expect(lastPayload("/settings")).toMatchObject({ autoCloseBotChats });
    expect(toggle.checked).toBe(autoCloseBotChats);
  }
});

it("leaves a bot chat that the server hides and keeps it hidden after a late notice", async () => {
  const { DEFAULT_UI_PREFS } = await import("@webircchat/shared");
  const store = await import("./lib/store");
  root = createRoot(host);
  act(() => store.handleEvent({ type: "init_state", data: state }));
  const prefs = (...hidden: string[]) => act(() => store.handleEvent({ type: "ui_prefs_update", data: { ...DEFAULT_UI_PREFS, hidden } }));
  const key = store.bufKey("n1", "Bot");
  const say = (id: number, over: Partial<Message>) => act(() => store.handleEvent({ type: "message", data: msg(id, { target: "Bot", fromNick: "Bot", type: "notice", ...over }) }));
  const isHidden = () => !!store.getState().hidden[key];
  const saves = () => calls.filter((c) => c.endsWith("/ui-prefs")).length;
  prefs();
  act(() => store.openBuffer("n1", "Bot"));
  prefs("n1/other");
  expect(store.getState().active).toEqual({ networkId: "n1", target: "Bot" });
  prefs("n1/other", "n1/bot");
  expect(store.getState().active).toEqual({ networkId: "n1", target: store.STATUS });
  const before = saves();
  say(1_000_001, { text: "** \x02Transfer\x02 Completed (1 GB)" });
  expect([isHidden(), saves()]).toEqual([true, before]);
  expect(store.getState().messages[key].at(-1)?.id).toBe(1_000_001);
  say(1_000_002, { text: "** Sending you pack #1" });
  expect([isHidden(), saves()]).toEqual([false, before + 1]);
  // Only notices count. A person may write the same words.
  prefs("n1/bot");
  say(1_000_003, { type: "privmsg", text: "transfer completed" });
  expect(isHidden()).toBe(false);
  // The chat was hidden while this browser was offline.
  act(() => store.openBuffer("n1", "Bot"));
  act(() => store.handleEvent({ type: "init_state", data: { ...state, uiPrefs: { ...DEFAULT_UI_PREFS, hidden: ["n1/bot"] } } }));
  expect(store.getState().active).toEqual({ networkId: "n1", target: store.STATUS });
});
