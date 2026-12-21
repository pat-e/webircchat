// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { PublicNetwork, PublicSettings } from "@webircchat/shared";
import { api } from "../lib/api";
import { getState, setState } from "../lib/store";
import { NetworkModal } from "./NetworkModal";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const presets = ["Sample", "Second", "Third", "Fourth"].map((name) => ({
  id: name, name, host: `irc.${name.toLowerCase()}.net`, port: 6697, tls: true, autoJoin: ["#chat"],
}));
const existing: PublicNetwork = {
  ...presets[0], host: "IRC.SAMPLE.NET", rejectUnauthorized: true, nick: "me", altNick: "", username: "u",
  realname: "r", saslUsername: "", autoConnect: true, createdAt: 1,
};
const initial = getState();
let root: Root;
let container: HTMLElement;
const close = vi.fn();
const button = (label: string) => [...container.querySelectorAll("button")].find((b) => b.textContent?.startsWith(label))!;
const click = async (label: string) => act(async () => button(label).click());
const open = async () => act(async () => root.render(<NetworkModal onClose={close} />));

beforeEach(() => {
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
  close.mockClear();
  setState({
    networks: [existing],
    settings: { defaultNick: "testnick", defaultAltNick: "alt", defaultUsername: "user", defaultRealname: "Test User", defaultNickServEmail: "", hasDefaultNickServPassword: false } as PublicSettings,
  });
  vi.spyOn(api, "presets").mockResolvedValue({ presets, includeDefaults: true, manualPath: "", configPath: "" });
  vi.spyOn(api, "createNetwork").mockResolvedValue(existing);
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  setState(initial);
  vi.restoreAllMocks();
});

it("disables saved hosts and starts on the first available preset in alphabetical order", async () => {
  await open();
  const select = container.querySelector("select")!;
  expect([...select.options].slice(0, 4).map((o) => o.value)).toEqual(["Fourth", "Sample", "Second", "Third"]);
  expect(select.options[1].disabled).toBe(true);
  expect(select.options[1].textContent).toContain("already added");
  expect(select.value).toBe("Fourth");
  expect(container.querySelector<HTMLInputElement>('[placeholder="irc.example.net"]')!.value).toBe("irc.fourth.net");
});

it("offers only Custom when the preset endpoint fails", async () => {
  vi.mocked(api.presets).mockRejectedValueOnce(new Error("offline"));
  await open();
  expect([...container.querySelectorAll("select option")].map((o) => o.getAttribute("value"))).toEqual(["custom"]);
});

it("starts on blank Custom when every preset is saved", async () => {
  setState({ networks: presets.map((p) => ({ ...existing, ...p })) });
  await open();
  expect(container.querySelector("select")!.value).toBe("custom");
  for (const placeholder of ["My network", "irc.example.net"])
    expect(container.querySelector<HTMLInputElement>(`[placeholder="${placeholder}"]`)!.value).toBe("");
});

it("blocks custom duplicates regardless of case or surrounding whitespace", async () => {
  await open();
  const input = container.querySelector<HTMLInputElement>('[placeholder="irc.example.net"]')!;
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, " irc.Sample.net ");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await click("Add network");
  expect(container.textContent).toContain('Already added as "Sample"');
  expect(api.createNetwork).not.toHaveBeenCalled();
  expect(close).not.toHaveBeenCalled();
});

it("checks only available presets and creates the remaining selections with the default identity", async () => {
  await open();
  await click("Multi-connect");
  const boxes = [...container.querySelectorAll<HTMLInputElement>('fieldset input[type="checkbox"]')];
  // 0: autoConnect; 1..4 in A-Z order: Fourth, Sample (disabled), Second, Third
  expect(boxes.map((b) => b.checked)).toEqual([true, true, false, true, true]);
  expect(boxes[2].disabled).toBe(true);
  await click("Deselect all");
  expect(button("Connect 0 networks").disabled).toBe(true);
  await click("Select all");
  expect(boxes[2].checked).toBe(false);
  act(() => boxes[4].click());
  await click("Connect 2 networks");
  expect(vi.mocked(api.createNetwork).mock.calls.map(([body]) => body)).toEqual(
    ["Fourth", "Second"].map((name) => ({
      name, host: `irc.${name.toLowerCase()}.net`, port: 6697, tls: true, autoJoin: ["#chat"],
      rejectUnauthorized: false, autoConnect: true, nick: "testnick", altNick: "alt", username: "user", realname: "Test User",
    })),
  );
  expect(close).toHaveBeenCalledOnce();
});

it("continues after errors and skips hosts added during the batch", async () => {
  vi.mocked(api.createNetwork).mockImplementationOnce(async () => {
    setState({ networks: [existing, { ...existing, ...presets[2] }] });
    throw new Error("failed");
  });
  await open();
  await click("Multi-connect");
  act(() => container.querySelector<HTMLInputElement>("fieldset input")!.click());
  await click("Add 3 networks");
  expect(vi.mocked(api.createNetwork).mock.calls.map(([body]) => [body.name, body.autoConnect])).toEqual([
    ["Fourth", false], ["Second", false],
  ]);
  expect(getState().toasts.at(-1)?.text).toBe("Added 1 network, 1 failed");
  expect(close).toHaveBeenCalledOnce();
});

it("shows primary language hints in the preset dropdown and Multi-connect list", async () => {
  vi.mocked(api.presets).mockResolvedValueOnce({
    presets: [
      { id: "en", name: "Sample", host: "irc.sample.net", port: 6697, tls: true, language: "English" },
      { id: "it", name: "Alpha", host: "irc.alpha.example", port: 6667, tls: false, language: "Italian" },
    ],
    includeDefaults: true, manualPath: "",
    configPath: "",
  });
  await open();
  const options = [...container.querySelectorAll("select option")].map((o) => o.textContent);
  expect(options[0]).toContain("Alpha [Italian]");
  await click("Multi-connect");
  expect(container.textContent).toContain("Italian");
  expect(container.textContent).toContain("English");
});

it("supports Enable SASL and Use NickServ credentials in the network editor", async () => {
  setState({
    networks: [existing],
    settings: { ...getState().settings!, hasDefaultNickServPassword: true } as PublicSettings,
  });
  vi.spyOn(api, "updateNetwork").mockResolvedValue({ ...existing, saslEnabled: true, saslUseNickServ: true });
  await act(async () => root.render(<NetworkModal network={existing} onClose={close} />));

  const findCheck = (label: string) =>
    [...container.querySelectorAll("label")].find((l) => l.textContent?.includes(label))!.querySelector<HTMLInputElement>("input")!;

  expect(container.textContent).not.toContain("Use NickServ credentials");
  await act(async () => findCheck("Enable SASL").click());
  // Automatically selects "Use NickServ credentials" when a default password is saved
  expect(findCheck("Use NickServ credentials").checked).toBe(true);
  expect(container.textContent).not.toContain("SASL username");

  // Unchecking reveals custom SASL fields; re-checking hides them again
  await act(async () => findCheck("Use NickServ credentials").click());
  expect(container.textContent).toContain("SASL username");
  await act(async () => findCheck("Use NickServ credentials").click());

  await click("Save changes");
  expect(vi.mocked(api.updateNetwork)).toHaveBeenCalledWith(
    existing.id,
    expect.objectContaining({ saslEnabled: true, saslUseNickServ: true }),
  );
});

it("joins the channel directly on an existing connected network when pasting an irc:// link", async () => {
  setState({
    networks: [existing],
    netStates: {
      [existing.id]: {
        networkId: existing.id,
        status: "connected",
        nick: "me",
        buffers: [{ target: "*status", topic: "", users: [], unread: 0, mentions: 0, joined: false }],
      },
    },
  });
  const sendSpy = vi.spyOn(api, "send").mockResolvedValue({ ok: true });
  await open();

  const linkInput = container.querySelector<HTMLInputElement>('[placeholder="irc://irc.example.org/chat"]')!;
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(linkInput, "irc://irc.sample.net/nibl");
    linkInput.dispatchEvent(new Event("input", { bubbles: true }));
  });

  expect(container.textContent).toContain("Already on Sample");
  expect(button("Join #nibl on Sample")).toBeTruthy();
  await click("Join #nibl on Sample");

  expect(api.createNetwork).not.toHaveBeenCalled();
  expect(sendSpy).toHaveBeenCalledWith(existing.id, "*status", "/join #nibl");
  expect(close).toHaveBeenCalledOnce();
});
