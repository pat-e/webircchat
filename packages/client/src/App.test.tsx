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
  settings: { maxConcurrentDownloads: 2, maxPerBot: 1, autoAcceptPolicy: "requested_only", speedLimitKBps: 0, autoExtract: false, deleteArchiveAfterExtract: false, preferSslDcc: false, passiveDccEnabled: false, passivePortMin: 50000, passivePortMax: 50020, publicIp: "", retryCount: 3, requestTimeoutSec: 90, defaultNick: "", defaultAltNick: "", defaultUsername: "me", defaultRealname: "WebIRC", ctcpVersion: "WebIRCChat 1.2", defaultNickServEmail: "me@example.com", hasDefaultNickServPassword: true, debugShowPasswords: false, chatlogAutoExportOnClear: true, chatlogExcludeAnnounces: true, chatRetentionDays: 0 },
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
  expect(versionSelect.value).toBe("WebIRCChat 1.2");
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
  setState({ view: "search", channelList: null, nickServModal: null, channelRequestHelper: null });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await click("!fetch Helper");
  const dialog = host.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("Manual request — #chat");
  expect(dialog.querySelector<HTMLInputElement>('input[aria-label="Manual request command"]')!.value).toBe("!fetch example.mkv");
  await act(async () => setState({ channelRequestHelper: null }));
  refreshed = true;
  await click("Refresh");
  expect(host.textContent).toContain("!new Helper");
  expect(calls.some((url) => url.includes("/xdcc/import") || url.includes("/xdcc/transfers"))).toBe(false);
});

it("opens the manual !get helper modal for #releases packs in Search without auto-sending", async () => {
  const { App } = await import("./App");
  const { getState, setState } = await import("./lib/store");
  const plainState: State = {
    ...state,
    requestRules: [{
      id: "plain", host: "plain.example", announceChannel: "#releases",
      requestChannel: "#requests", commandPrefix: "!get", note: "Request in #requests.",
    }],
    networks: [
      { ...state.networks[0], id: "abj", name: "Plain", host: "irc.plain.example" },
    ],
    states: [
      {
        networkId: "abj",
        status: "connected",
        nick: "me",
        buffers: [
          buf("*status", { joined: false }),
          buf("#requests"),
          buf("#releases"),
        ],
      },
    ],
  };
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      calls.push(`${init?.method ?? "GET"} ${url}`);
      const body = url.includes("/xdcc/search")
        ? {
            results: [
              {
                source: "local",
                host: "irc.plain.example",
                networkId: "abj",
                channel: "#releases",
                bot: "BEAST-X-DELTA",
                packNumber: 1461,
                size: "12G",
                filename: "I.Robot.2004.German.DTS.DL.1080p.BluRay.x264-VECTOR.mkv",
              },
            ],
            warnings: [],
            totalIndexed: 1,
          }
        : url.includes("/messages")
          ? history
          : url.includes("/state")
            ? plainState
            : { basePath: "" };
      return new Response(JSON.stringify(body), { status: 200 });
    }),
  );
  setState({ view: "search", channelList: null, nickServModal: null, channelRequestHelper: null });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await flush();

  await click("!get Helper");
  const dialog = host.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("Manual request — #requests");
  const cmdInput = dialog.querySelector<HTMLInputElement>('input[aria-label="Manual request command"]')!;
  expect(cmdInput.value).toBe("!get I.Robot.2004.German.DTS.DL.1080p.BluRay.x264-VECTOR.mkv");
  // Never sends an automatic XDCC request
  expect(calls.some((c) => c.includes("/xdcc/import") || c.includes("/xdcc/transfers"))).toBe(false);

  // Switching to #requests opens that channel cleanly without sending !get
  await click("Go to #requests");
  expect(host.querySelector('[role="dialog"]')).toBeNull();
  expect(getState().view).toBe("chat");
  expect(getState().active).toEqual({ networkId: "abj", target: "#requests" });
});

it("opens the manual !get/!sget helper modal for Secure #packs packs in #lounge", async () => {
  const { App } = await import("./App");
  const { getState, setState } = await import("./lib/store");
  const sceneState: State = {
    ...state,
    requestRules: [{
      id: "secure", host: "secure.example", announceChannel: "#packs",
      requestChannel: "#lounge", commandPrefix: "!get", sslCommandPrefix: "!sget", note: "Request in #lounge.",
    }],
    settings: { ...state.settings, preferSslDcc: true },
    networks: [
      { ...state.networks[0], id: "sp2p", name: "Secure", host: "irc.secure.example" },
    ],
    states: [
      {
        networkId: "sp2p",
        status: "connected",
        nick: "me",
        buffers: [
          buf("*status", { joined: false }),
          buf("#packs"),
          buf("#lounge"),
        ],
      },
    ],
  };
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      calls.push(`${init?.method ?? "GET"} ${url}`);
      const body = url.includes("/xdcc/search")
        ? {
            results: [
              {
                source: "local",
                host: "irc.secure.example",
                networkId: "sp2p",
                channel: "#packs",
                bot: "TS-BOT1",
                packNumber: 42,
                size: "2.4G",
                filename: "Example.Movie.2026.1080p.mkv",
              },
            ],
            warnings: [],
            totalIndexed: 1,
          }
        : url.includes("/messages")
          ? history
          : url.includes("/state")
            ? sceneState
            : { basePath: "" };
      return new Response(JSON.stringify(body), { status: 200 });
    }),
  );
  setState({ view: "search", channelList: null, nickServModal: null, channelRequestHelper: null });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  await flush();

  await click("!get Helper");
  const dialog = host.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("Manual request — #lounge");
  const cmdInput = dialog.querySelector<HTMLInputElement>('input[aria-label="Manual request command"]')!;
  expect(cmdInput.value).toBe("!get Example.Movie.2026.1080p.mkv");
  await click("!sget (TLS)");
  expect(cmdInput.value).toBe("!sget Example.Movie.2026.1080p.mkv");
  expect(calls.some((c) => c.includes("/xdcc/import") || c.includes("/xdcc/transfers"))).toBe(false);

  await click("Go to #lounge");
  expect(host.querySelector('[role="dialog"]')).toBeNull();
  expect(getState().view).toBe("chat");
  expect(getState().active).toEqual({ networkId: "sp2p", target: "#lounge" });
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
    String(url).endsWith("/api/config") ? Response.json({ basePath: "", chatlogDir: "/irc/chatlogs" }) : base(url, init),
  );
  setState({ view: "settings", nickServModal: null, firstRunOpen: false });
  root = createRoot(host);
  await act(async () => root.render(<App />));
  await flush();
  const card = [...host.querySelectorAll("section")].find((s) => s.querySelector("h3")?.textContent === "Chatlogs & retention")!;
  expect(card.textContent).toContain("/irc/chatlogs");
  const [auto, exclude] = card.querySelectorAll<HTMLInputElement>('input[type="checkbox"]');
  const select = card.querySelector("select")!;
  expect([auto.checked, exclude.checked, select.value]).toEqual([true, true, "0"]);
  expect([...select.options].map((o) => [o.value, o.text])).toEqual([["0", "Off"], ["1", "1 day"], ["7", "1 week"], ["30", "1 month"], ["90", "3 months"]]);
  await act(async () => auto.click());
  await act(async () => exclude.click());
  act(() => {
    select.value = "30";
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
  const saved = { chatlogAutoExportOnClear: false, chatlogExcludeAnnounces: false, chatRetentionDays: 30 };
  vi.mocked(fetch).mockResolvedValueOnce(Response.json({ ...state.settings, ...saved, chatRetentionDays: 14 }));
  await click("Save");
  expect(lastPayload("/settings")).toMatchObject(saved);
  // A value set through the API stays selectable.
  expect(select.selectedOptions[0].text).toBe("14 days");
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
    toasts: [], nickServModal: null, firstRunOpen: false, channelList: null, channelRequestHelper: null,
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
