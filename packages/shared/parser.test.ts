import { it, expect } from "vitest";
import { isXdccAnnounce, parseSmartPaste, parsePackAnnouncements } from "./src";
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
  "**bold**",
  "this is **important** text",
  "hello **world**",
  "Anyone around?",
  "I'm looking for a listing of channels",
  "Search results for current bandwidth: 0 matches",
])("keeps non-announce %s visible", (text) => {
  expect(isXdccAnnounce({ type: "privmsg", text })).toBe(false);
});
