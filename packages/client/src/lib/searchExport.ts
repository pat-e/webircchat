// Pure helpers for the plain-text export of Search results.
import type { SearchResult } from "@webircchat/shared";
import { dayKey, formatBytes, formatDateTime } from "./format";

export type SortKey = "filename" | "size" | "bot" | "packNumber" | "announced";
export type Sort = { key: SortKey; dir: 1 | -1 } | null;

/** The most results that the server returns for one search. */
const RESULT_LIMIT = 500;

export interface SearchExport {
  /** The rows in display order. */
  rows: SearchResult[];
  /** The query that produced the rows. */
  query: string;
  channel?: string;
  bot?: string;
  sort: Sort;
  totalIndexed?: number | null;
  now?: number;
}

const SORT_LABELS: Record<SortKey, [ascending: string, descending: string]> = {
  filename: ["Filename (A-Z)", "Filename (Z-A)"],
  size: ["Size (smallest first)", "Size (largest first)"],
  bot: ["Bot (A-Z)", "Bot (Z-A)"],
  packNumber: ["Pack (ascending)", "Pack (descending)"],
  announced: ["Announced (oldest first)", "Announced (newest first)"],
};

/** No sorting means newest first. */
export function sortLabel(sort: Sort): string {
  const { key, dir } = sort ?? { key: "announced", dir: -1 };
  return SORT_LABELS[key][dir === 1 ? 0 : 1];
}

const oneLine = (text: string) => text.replace(/[\r\n]+/g, " ");
// Count code points, so that an emoji does not count twice.
const widthOf = (text: string) => [...text].length;

export function formatSearchExport({ rows, query, channel, bot, sort, totalIndexed, now = Date.now() }: SearchExport): string {
  const capped = rows.length === RESULT_LIMIT && (totalIndexed ?? 0) > RESULT_LIMIT;
  const header = [
    "WebIRCChat Search Export",
    `Search:   ${query.trim() || "(all packs)"}`,
    ...(channel ? [`Channel:  ${channel}`] : []),
    ...(bot ? [`Bot:      ${bot}`] : []),
    `Sort:     ${sortLabel(sort)}`,
    `Exported: ${formatDateTime(now)}`,
    `Results:  ${rows.length} pack${rows.length === 1 ? "" : "s"}${capped ? ` (showing top ${RESULT_LIMIT})` : ""}`,
  ].map(oneLine);

  const titles = ["Filename", "Size", "Bot", "Pack", "Announced", "Network / Channel"];
  const cells = rows.map((r) =>
    [
      r.filename || "(unknown)",
      r.size || formatBytes(r.sizeBytes ?? null),
      r.bot || "—",
      `#${r.packNumber}`,
      r.updatedAt ? formatDateTime(r.updatedAt) : "—",
      [r.host, r.channel].filter(Boolean).join("/") || "—",
    ].map(oneLine),
  );
  const widths = titles.map((title, i) => cells.reduce((max, row) => Math.max(max, widthOf(row[i])), title.length));
  const line = (row: string[]) =>
    row.map((cell, i) => (i === row.length - 1 ? cell : cell + " ".repeat(widths[i] - widthOf(cell)))).join("  ");

  return [...header, "", line(titles), widths.map((w) => "-".repeat(w)).join("  "), ...cells.map(line)].join("\n") + "\n";
}

export function searchExportFilename(query: string, now = Date.now()): string {
  const slug = query.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-/, "").slice(0, 40).replace(/-$/, "");
  return `webircchat-search-${slug ? `${slug}-` : ""}${dayKey(now)}.txt`;
}
