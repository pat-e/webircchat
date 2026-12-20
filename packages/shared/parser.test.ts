import { it, expect } from "vitest";
import { parseSmartPaste, parsePackAnnouncements } from "./src";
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
