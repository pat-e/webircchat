import type { Pack } from "./index";
export interface ParsedIrcUrl {
  host: string;
  port: number;
  tls: boolean;
  channels: string[];
}
export interface ParsedXdccRequest {
  bot: string;
  packNumber: number;
  ssl?: boolean;
}
function decode(s: string) {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
}
export function parseSmartPaste(text: string, defaultBot = "") {
  const urls: ParsedIrcUrl[] = [],
    requests: ParsedXdccRequest[] = [];
  let last = defaultBot;
  for (const line of text.split(/\r?\n/)) {
    for (const m of line.matchAll(
      /\b(ircs?):\/\/(\[[\da-f:]+\]|[\w.-]+)(?::(\d+))?(?:\/([^\s?<>]*))?/gi,
    )) {
      const tls = m[1].length === 4;
      urls.push({
        host: m[2].replace(/[\[\]]/g, ""),
        tls,
        port: Number(m[3] || (tls ? 6697 : 6667)),
        channels: decode(m[4] || "")
          .split(",")
          .filter(Boolean)
          .map((c) => (/^[#&]/.test(c) ? c : "#" + c)),
      });
    }
    const nibl = line.match(/nibl\.co\.uk\/bots\/([^/?\s]+)/i);
    if (nibl) last = decode(nibl[1]);
    for (const m of line.matchAll(
      /(?:(?:\/msg\s+|!|(?:^|\s))([^\s!/:]{1,128}):?\s+)?\bxdcc\s+(s?(?:send|batch))\s+((?:#?\d+(?:-#?\d+)?)(?:\s*,\s*#?\d+(?:-#?\d+)?)*)/gi,
    )) {
      last = m[1]?.replace(/^<|>$/g, "") || last;
      const ssl = m[2].toLowerCase().startsWith("s") && m[2].toLowerCase() !== "send";
      for (const range of m[3].replaceAll("#", "").split(",")) {
        const [start, end = start] = range.split("-").map(Number);
        if (!Number.isSafeInteger(end) || start < 1 || end - start > 1000)
          continue;
        for (let n = start; n <= end && requests.length < 1000; n++)
          requests.push(ssl ? { bot: last, packNumber: n, ssl: true } : { bot: last, packNumber: n });
      }
    }
  }
  return { urls, requests };
}
/** The notice that a bot sends after a download. */
export function isTransferCompleted(text: string): boolean {
  return /\btransfer\s+(?:completed|succeeded|finished)\b/i.test(text.replace(/\x03\d{0,2}(?:,\d{1,2})?|[\x00-\x1f]/g, ""));
}
export function parsePackAnnouncements(text: string, bot: string): Pack[] {
  const clean = text
    .replace(/\x03\d{0,2}(?:,\d{1,2})?|[\x00-\x1f]/g, "")
    .trim();
  if (REMOVAL_RES.some((re) => re.test(clean))) return [];
  const m = clean.match(
    /^[^\w#\[/]*\[?#(\d+)\]?\s+(?:\d+x\s+)?(?:\[\s*([\d.]+\s*[KMGT]?i?B?)\s*\]\s*)?(.+)$/i,
  );
  if (m) return [{ bot, packNumber: +m[1], size: m[2], filename: m[3] }];
  const reqs = parseSmartPaste(clean, bot).requests;
  if (reqs.length === 1) {
    const sizeMatch = clean.match(/[\[(]\s*([\d.]+\s*[KMGT]i?B?)\s*[\])]/i);
    const beforeCmd = clean
      .replace(/(?:\/msg\s+[^\s]+\s+)?xdcc\s+s?(?:send|batch)\s+#?\d+.*$/i, "")
      .replace(/^\s*(?:\[(?:NEW|PACK|XDCC)\]|New Pack:)\s*/i, "")
      .replace(/\s*(?:::|--|\||-)\s*$/, "")
      .replace(/[\[(]\s*[\d.]+\s*[KMGT]i?B?\s*[\])]\s*$/i, "")
      .trim();
    if (beforeCmd.length >= 3) {
      return [{ ...reqs[0], size: sizeMatch?.[1], filename: beforeCmd }];
    }
  }
  return reqs;
}
const NUKE_ANNOUNCE_RE =
  /^(?:(\S{10,})\s+has\s+been\s+(?:UN-?)?NUKED\b|\[?(?:UN-?)?NUKED?\]?:?\s+(\S{10,})(?:\s|$))/iu;

function isNukeAnnounce(clean: string): boolean {
  const match = NUKE_ANNOUNCE_RE.exec(clean);
  const release = match?.[1] ?? match?.[2] ?? "";
  return /[._-]/.test(release);
}

// Keep these in line with removedPack and removedPacks in the server's parser.go.
const REMOVAL_RES = [
  /^removed\s+-\s+#0*[1-9]\d*(?:\s+-\s+\S.*)?$/i,
  /^removed\s+pack\s+#?0*[1-9]\d*(?:\s+\[.+\]|\s+(?:-\s+)?\S+\.\w{2,4}|\s+-\s+\S.*\.\w{2,4})?(?:\s+\(files?\s+\w+\))?$/i,
  /^(?:[^\s:]+:\s+)?\[pack\s+#?0*[1-9]\d*\]\s+removed(?:\s+\(files?\s+\w+\))?$/i,
  /^removed\s+-\s+\d+\s+packs?(?:\s+\([^()]*\))?$/i,
];

const ANNOUNCE_RE =
  /\b(?:total offered|to request a file,? type|packs offered|xdcc\s+(?:s?send|s?batch|list|info|stop|queue)|bandwidth usage|slots? open)\b|^(?:\*+\s*)?(?:for a listing|to stop this listing|to request details|total transferred|current bandwidth|record bandwidth)\b|^SUBS:\s+Found\s+\d+\s+Online\s+Users?\s+With\s+Subscriptions?\s+for\b/i;
export function isXdccAnnounce(m: {
  type: string;
  text: string;
  detectedPacks?: readonly unknown[];
}) {
  if (m.type !== "privmsg" && m.type !== "notice") return false;
  if (m.detectedPacks?.length) return true;
  const clean = m.text
    .replace(/\x03\d{0,2}(?:,\d{1,2})?|[\x00-\x1f]/g, "")
    .trim();
  return (
    ANNOUNCE_RE.test(clean) ||
    /^\*{2,}\s+\S[\s\S]*\s+\*{2,}$/.test(clean) ||
    isNukeAnnounce(clean) ||
    REMOVAL_RES.some((re) => re.test(clean))
  );
}
