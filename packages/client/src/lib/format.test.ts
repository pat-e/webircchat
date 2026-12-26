import { describe, expect, it } from "vitest";
import {
  formatAgo,
  formatBytes,
  formatEta,
  formatSpeed,
  nickColor,
  parseIrcFormat,
  parseSizeText,
  redactForStream,
  splitUrls,
  stripFormat,
} from "./format";

describe("formatAgo", () => {
  const now = new Date(2026, 11, 26, 12).getTime();
  const min = 60_000, hour = 60 * min, day = 24 * hour;
  it("shows a compact age", () => {
    const ages = [-hour, 0, min - 1, min, hour - 1, hour, day - 1, day, 7 * day - 1];
    expect(ages.map((age) => formatAgo(now - age, now))).toEqual(["just now", "just now", "just now", "1m ago", "59m ago", "1h ago", "23h ago", "1d ago", "6d ago"]);
  });
  it("shows a date after a week, with the year only if it differs", () => {
    const old = formatAgo(now - 7 * day, now);
    expect(old).toContain("19");
    expect(old).not.toContain("2026");
    expect(formatAgo(new Date(2025, 11, 24).getTime(), now)).toContain("2025");
  });
  it("shows a dash for an unknown time", () => {
    expect([formatAgo(0), formatAgo(undefined), formatAgo(null)]).toEqual(["—", "—", "—"]);
  });
});

describe("parseIrcFormat", () => {
  it("handles toggles and reset", () => {
    const s = parseIrcFormat("a\x02b\x1dc\x0fd");
    expect(s.map((x) => x.text)).toEqual(["a", "b", "c", "d"]);
    expect(s[1].bold).toBe(true);
    expect(s[2].bold && s[2].italic).toBe(true);
    expect(s[3].bold || s[3].italic).toBe(false);
  });
  it("handles underline, strike and reverse", () => {
    const s = parseIrcFormat("\x1fu\x1e\x16r");
    expect(s[0].underline).toBe(true);
    expect(s[1].underline && s[1].strike && s[1].reverse).toBe(true);
  });
  it("parses colours with and without background", () => {
    const s = parseIrcFormat("\x034red\x0312,1blue-on-black\x03plain");
    expect(s[0].fg).toBe("#ff0000");
    expect(s[1].fg).toBe("#0000fc");
    expect(s[1].bg).toBe("#000000");
    expect(s[2].fg).toBeNull();
    expect(s[2].bg).toBeNull();
  });
  it("does not swallow digits after a two digit colour", () => {
    const s = parseIrcFormat("\x03041234");
    expect(s[0].text).toBe("1234");
    expect(s[0].fg).toBe("#ff0000");
  });
  it("treats 99 as default colour", () => {
    expect(parseIrcFormat("\x0399x")[0].fg).toBeNull();
  });
  it("strips codes", () => {
    expect(stripFormat("\x02\x0304,02hi\x0f there")).toBe("hi there");
  });
});

describe("splitUrls", () => {
  it("finds urls and trims punctuation", () => {
    const p = splitUrls("see https://example.com/a(b), and www.foo.bar.");
    expect(p.filter((x) => x.url).map((x) => x.url)).toEqual([
      "https://example.com/a(b)",
      "https://www.foo.bar",
    ]);
    expect(p.map((x) => x.text).join("")).toBe("see https://example.com/a(b), and www.foo.bar.");
  });
});

describe("number formatting", () => {
  it("formats bytes, speed and eta", () => {
    expect(formatBytes(1536)).toBe("1.50 KB");
    expect(formatBytes(null)).toBe("—");
    expect(formatSpeed(2.5 * 1024 * 1024)).toBe("2.50 MB/s");
    expect(formatSpeed(512 * 1024)).toBe("512 KB/s");
    expect(formatEta(3725)).toBe("1h 02m");
    expect(formatEta(75)).toBe("1m 15s");
    expect(parseSizeText("1.5G")).toBe(1.5 * 1024 ** 3);
  });
  it("nick colour is deterministic", () => {
    expect(nickColor("Alice")).toBe(nickColor("alice"));
  });
});

describe("redactForStream", () => {
  it("masks hostmasks, reverse DNS, IPs, and emails while preserving timestamps and URLs", () => {
    expect(
      redactForStream("Last login from: ~wirc2781@business-176-095-233-179.static.arcor-ip.net on Dec 21 13:39:53 2026 +0000."),
    ).toBe("Last login from: ~wirc2781@[host hidden] on Dec 21 13:39:53 2026 +0000.");
    expect(redactForStream("*** Found your hostname: business-176-095-233-179.static.arcor-ip.net")).toBe(
      "*** Found your hostname: [host hidden]",
    );
    expect(redactForStream("*** Found your hostname (cached)")).toBe("*** Found your hostname (cached)");
    expect(redactForStream("*** Your host is masked (Sample-D02F13F4.static.arcor-ip.net)")).toBe(
      "*** Your host is masked ([host hidden])",
    );
    expect(redactForStream("Registered to pat@example.com from 176.95.233.179 or 2001:db8::1")).toBe(
      "Registered to [email hidden] from [IP hidden] or [IP hidden]",
    );
    expect(redactForStream("see https://example.org/guides/sasl for help")).toBe(
      "see https://example.org/guides/sasl for help",
    );
  });
});
