import { describe, expect, it } from "vitest";
import type { SearchResult } from "@webircchat/shared";
import { formatSearchExport, searchExportFilename, sortLabel, type Sort } from "./searchExport";

// Local time, so that the tests pass in every timezone.
const now = new Date(2026, 4, 6, 7, 8).getTime();
const row = (over: Partial<SearchResult> = {}): SearchResult => ({
  source: "local", host: "irc.example.net", channel: "#chat", bot: "Bot", packNumber: 7, filename: "a.mkv", size: "1.4G", updatedAt: new Date(2026, 0, 2, 3, 4).getTime(), ...over,
});

describe("formatSearchExport", () => {
  it("writes the header and an aligned table", () => {
    const rows = [row({ filename: "Some.Long.File.mkv" }), row({ bot: "LongBotName", packNumber: 1234, size: undefined, sizeBytes: 1536 })];
    expect(formatSearchExport({ rows, query: " show 1080p ", channel: "#chat (Sample)", bot: "Bot", sort: null, now })).toBe(
      [
        "WebIRCChat Search Export",
        "Search:   show 1080p",
        "Channel:  #chat (Sample)",
        "Bot:      Bot",
        "Sort:     Announced (newest first)",
        "Exported: 2026-05-06 07:08",
        "Results:  2 packs",
        "",
        "Filename            Size     Bot          Pack   Announced         Network / Channel",
        "------------------  -------  -----------  -----  ----------------  ---------------------",
        "Some.Long.File.mkv  1.4G     Bot          #7     2026-01-02 03:04  irc.example.net/#chat",
        "a.mkv               1.50 KB  LongBotName  #1234  2026-01-02 03:04  irc.example.net/#chat",
        "",
      ].join("\n"),
    );
  });

  it("names an empty query and leaves out unused filters", () => {
    const text = formatSearchExport({ rows: [row()], query: "  ", sort: null, now });
    expect(text).toContain("Search:   (all packs)\nSort:     ");
    expect(text).toContain("Results:  1 pack\n");
    expect(text).not.toMatch(/^(Channel|Bot):/m);
  });

  it("fills in missing fields and keeps each pack on one line", () => {
    const text = formatSearchExport({
      rows: [
        row({ filename: "", size: undefined, bot: "", updatedAt: undefined, host: "", channel: "" }),
        row({ filename: "two\r\nlines\nhere", channel: "" }),
      ],
      query: "", sort: null, now,
    });
    const lines = text.split("\n");
    expect(lines.at(-3)!.split(/ {2,}/)).toEqual(["(unknown)", "—", "—", "#7", "—", "—"]);
    expect(lines.at(-2)).toMatch(/^two lines here {2}1\.4G .* {2}irc\.example\.net$/);
    expect(lines.at(-1)).toBe("");
    expect(text).not.toContain("\r");
    expect(lines.filter((l) => l !== l.trimEnd())).toEqual([]);
  });

  it("aligns names with characters outside the BMP", () => {
    const lines = formatSearchExport({ rows: [row({ filename: "🎬 movie.mkv" }), row({ filename: "0123456789.mkv" })], query: "", sort: null, now }).split("\n");
    expect([...lines.at(-3)!].indexOf("1")).toBe(16);
    expect(lines.at(-2)!.indexOf("1.4G")).toBe(16);
  });

  it("notes when the server limit cut the results", () => {
    const text = (count: number, totalIndexed: number | null) => formatSearchExport({ rows: Array.from({ length: count }, () => row()), query: "", sort: null, totalIndexed, now });
    expect(text(500, 501)).toContain("Results:  500 packs (showing top 500)\n");
    expect(text(500, 500)).toContain("Results:  500 packs\n");
    expect(text(499, 9000)).toContain("Results:  499 packs\n");
    expect(text(500, null)).toContain("Results:  500 packs\n");
  });
});

it("describes every sorting", () => {
  const cases: [Sort, string][] = [
    [null, "Announced (newest first)"],
    [{ key: "announced", dir: -1 }, "Announced (newest first)"],
    [{ key: "announced", dir: 1 }, "Announced (oldest first)"],
    [{ key: "filename", dir: 1 }, "Filename (A-Z)"],
    [{ key: "filename", dir: -1 }, "Filename (Z-A)"],
    [{ key: "size", dir: 1 }, "Size (smallest first)"],
    [{ key: "size", dir: -1 }, "Size (largest first)"],
    [{ key: "bot", dir: 1 }, "Bot (A-Z)"],
    [{ key: "bot", dir: -1 }, "Bot (Z-A)"],
    [{ key: "packNumber", dir: 1 }, "Pack (ascending)"],
    [{ key: "packNumber", dir: -1 }, "Pack (descending)"],
  ];
  for (const [sort, label] of cases) expect(sortLabel(sort)).toBe(label);
});

it("builds the export filename from the query", () => {
  const cases: [string, string][] = [
    ["", "webircchat-search-2026-05-06.txt"],
    ["  Show 1080p !720p !-GROUP ", "webircchat-search-show-1080p-720p-group-2026-05-06.txt"],
    ["../Ünï_cödé/..", "webircchat-search-n-c-d-2026-05-06.txt"],
    ["日本語 !?", "webircchat-search-2026-05-06.txt"],
    ["a".repeat(60), `webircchat-search-${"a".repeat(40)}-2026-05-06.txt`],
    [`${"a".repeat(39)} bcd`, `webircchat-search-${"a".repeat(39)}-2026-05-06.txt`],
  ];
  for (const [query, name] of cases) expect(searchExportFilename(query, now)).toBe(name);
});
