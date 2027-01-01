import { readFileSync } from "node:fs";
import { it, expect } from "vitest";
import {
  formatChannelRequestCommand,
  isPassiveDccBot,
  isTransferCompleted,
  isXdccAnnounce,
  matchesCustomFilter,
  parseCustomFilters,
  parseSmartPaste,
  parsePackAnnouncements,
  shouldUseChannelRequestSsl,
} from "./src";
it("decodes IRC URLs and optional hashes", () => {
  expect(
    parseSmartPaste("irc://irc.test:7000/#one,two ircs://host/%23foo").urls,
  ).toEqual([
    { host: "irc.test", port: 7000, tls: false, channels: ["#one", "#two"] },
    { host: "host", port: 6697, tls: true, channels: ["#foo"] },
  ]);
});
it("reads NIBL and multiple send formats", () => {
  const bot = "ASource|Gerozaemon";
  expect(
    parseSmartPaste(
      "/msg " +
        bot +
        " xdcc send #70,#71\nhttps://nibl.co.uk/bots/" +
        bot +
        "\nxdcc send 72",
    ).requests,
  ).toEqual([70, 71, 72].map((packNumber) => ({ bot, packNumber })));
});
it("expands batch ranges", () =>
  expect(
    parseSmartPaste(
      "/msg Bot xdcc batch 10-15\nxdcc batch 10,12,15-17",
    ).requests.map((p) => p.packNumber),
  ).toEqual([10, 11, 12, 13, 14, 15, 10, 12, 15, 16, 17]));
it("indexes pack announcements", () => {
  expect(
    parsePackAnnouncements("#123  4x [1.2G] Some.Release.mkv", "Bot")[0],
  ).toEqual({
    packNumber: 123,
    bot: "Bot",
    size: "1.2G",
    filename: "Some.Release.mkv",
  });
  expect(
    parsePackAnnouncements("[#123] [850M] file.zip", "Bot")[0].filename,
  ).toBe("file.zip");
  expect(parsePackAnnouncements("!bot xdcc send #123", "Other")[0].bot).toBe(
    "bot",
  );
});

it.each([
  "** BEAST **",
  "** Welcome to the b0nez Yard **",
  "** (¯`·._.·[ Brought to you by #THE.SOURCE® ]·._.·´¯) **",
  "  \x0304,01** \x02BEAST\x02 **\x0f  ",
  "\x02** Welcome to the \x0312b0nez Yard **\x0f",
  "For a listing type /msg Bot xdcc list",
  "To stop this listing type /msg Bot xdcc stop",
  "To request details type /msg Bot xdcc info",
  "Total transferred: 12 GB",
  "Current bandwidth: 150 KB/s",
  "Record bandwidth: 800 KB/s",
  "** 6980 packs ** 0 of 1 slot open, Queue: 0/100, Record: 24865.3kB/s",
  "/msg Bot xdcc queue",
])("recognizes iroffer announce %s", (text) => {
  expect(isXdccAnnounce({ type: "privmsg", text })).toBe(true);
  expect(isXdccAnnounce({ type: "notice", text })).toBe(true);
});

it.each([
  "Thieves.Highway.2025.2160p.HDR.WEB.H265-MEE has been NUKED! [mislabeled.HDR.2160p_rule.19.4]",
  "[NUKE] Some.Release.2026-GRP",
  "\x0304Some.Release.2026-GRP\x0f has been \x02NUKED!\x02",
  "Thieves.Highway.2025.2160p.HDR.WEB.H265-MEE has been UN-NUKED! [get.dirfix]",
  "Some.Release.2026-GRP has been UNNUKED!",
  "[UNNUKE] Some.Release.2026-GRP",
  "[UN-NUKE] Some.Release.2026-GRP",
  "\x0304Some.Release.2026-GRP\x0f has been \x02UN-NUKED!\x02",
])("recognizes [EWG]-LOVE nuke %s", (text) => {
  expect(isXdccAnnounce({ type: "privmsg", text })).toBe(true);
  expect(isXdccAnnounce({ type: "notice", text })).toBe(true);
  expect(isXdccAnnounce({ type: "action", text })).toBe(false);
});

it.each([
  "SUBS: Found 1 Online User With Subscription for Ranma.1-2.2024.S03E12.1080p.NF.WEB-DL.DDP5.1.H264-GeneMige",
  "SUBS: Found 2 Online Users With Subscriptions for Emily.in.Paris.S06E09.1080p.WEB.h264-ETHEL",
  "\x0304SUBS:\x0f Found \x03031\x0f Online User With Subscription for Foo.Bar-GRP",
])("recognizes TS-Search subscription announce %s", (text) => {
  expect(isXdccAnnounce({ type: "privmsg", text })).toBe(true);
  expect(isXdccAnnounce({ type: "notice", text })).toBe(true);
});

it.each([
  "!search Strike S06",
  "!sub TV-X265 The.Spot.S01*1080p*MeGusta",
  "!movies",
  "anyone have subs for this?",
  "short.txt has been UN-NUKED!",
  "[UNNUKE] conversation",
  "I heard Some.Release.2026-GRP has been UN-NUKED!",
  "short.txt has been NUKED!",
  "[NUKE] conversation",
  "I heard Some.Release.2026-GRP has been NUKED!",
  "**bold**",
  "this is **important** text",
  "hello **world**",
  "Anyone around?",
  "I'm looking for a listing of channels",
  "Search results for current bandwidth: 0 matches",
])("keeps non-announce %s visible", (text) => {
  expect(isXdccAnnounce({ type: "privmsg", text })).toBe(false);
});

it.each([
  "removed - #22301 - Superman Batman Apocalypse (2010) - 720p BdRip.mp4 (file deleted)",
  "\x0304removed\x0f - \x02#22301\x02 - \x0312,01Some File.mp4 (file deleted)",
  "Removed Pack 42 [Some.File.mkv]",
  "Removed Pack #42 Some.File.mkv",
  "[Pack 42] removed",
  "iroffer: [Pack 42] removed",
  "removed - 176 packs (files deleted)",
  "removed - 1 pack (file deleted)",
])("recognizes pack removal %s", (text) => {
  expect(isXdccAnnounce({ type: "privmsg", text })).toBe(true);
  expect(isXdccAnnounce({ type: "notice", text })).toBe(true);
  expect(isXdccAnnounce({ type: "action", text })).toBe(false);
  expect(parsePackAnnouncements(text, "Bot")).toEqual([]);
});

it.each([
  "I removed #1 from my list",
  "removed #1 from my list",
  "removed - #0 - file.mkv",
  "removed pack 42 from my list",
  "Removed pack #42 because it was broken",
  "removed - 176 packs of cards from my desk",
  "[Pack 42] removed by mistake?",
  "who said: [Pack 42] removed",
])("keeps chat about removals visible: %s", (text) => {
  expect(isXdccAnnounce({ type: "privmsg", text })).toBe(false);
});

// The server's parser tests run the same cases.
const filterCases = JSON.parse(readFileSync(new URL("./custom-filters.cases.json", import.meta.url), "utf8")) as {
  name: string;
  content: string;
  count: number;
  messages: { target: string; type: string; fromNick: string; text: string; isSearchReply?: boolean; want: boolean }[];
}[];
it.each(filterCases)("applies custom filters: $name", ({ content, count, messages }) => {
  const rules = parseCustomFilters(content);
  expect(rules.count).toBe(count);
  for (const { want, ...m } of messages) expect([m, matchesCustomFilter(rules, m)]).toEqual([m, want]);
});
it("recognizes passive DCC bots by |P|", () => {
  for (const bot of ["TS|P|BOT1", "ts|p|bot1", "|P|"]) expect(isPassiveDccBot(bot)).toBe(true);
  for (const bot of ["TS-BOT1", "TS|BOT", "P|Bot", "Bot|P", ""]) expect(isPassiveDccBot(bot)).toBe(false);
});
it("picks the SSL channel request command only if wanted and possible", () => {
  const plain = { id: "r", announceChannel: "#a", requestChannel: "#b", commandPrefix: "!get", note: "" };
  const rule = { ...plain, sslCommandPrefix: "!sget" };
  expect(shouldUseChannelRequestSsl(rule, "TS-BOT1", true)).toBe(true);
  expect(shouldUseChannelRequestSsl(rule, "TS|P|BOT1", true)).toBe(false);
  expect(shouldUseChannelRequestSsl(rule, "ts|p|bot1", true)).toBe(false);
  expect(shouldUseChannelRequestSsl(rule, "TS-BOT1", false)).toBe(false);
  expect(shouldUseChannelRequestSsl(rule, "TS-BOT1")).toBe(false);
  expect(shouldUseChannelRequestSsl(plain, "TS-BOT1", true)).toBe(false);
  const pack = { bot: "TS-BOT1", packNumber: 4, filename: "a.mkv" };
  expect(formatChannelRequestCommand(rule, pack, { ssl: true })).toBe("!sget a.mkv");
  expect(formatChannelRequestCommand(rule, { ...pack, filename: "" })).toBe("!get #4");
});
it("recognizes the notice after a download", () => {
  for (const text of ["** Transfer Completed (1 GB, 3m, 5 MB/s)", "** \x02Trans\x02fer \x0303succeeded", "transfer  finished."]) expect(isTransferCompleted(text)).toBe(true);
  for (const text of ["** Sending you pack #1", "** Transfer failed", "Transfer incomplete", "Transfers completed today: 5"]) expect(isTransferCompleted(text)).toBe(false);
});
