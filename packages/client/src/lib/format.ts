// Pure helpers: mIRC formatting parser, URL splitting, nick colours, number formatting.

export const MIRC_COLORS: string[] = [
  "#ffffff", "#000000", "#00007f", "#009300", "#ff0000", "#7f0000", "#9c009c", "#fc7f00",
  "#ffff00", "#00fc00", "#009393", "#00ffff", "#0000fc", "#ff00ff", "#7f7f7f", "#d2d2d2",
  // 16–98 extended palette
  "#470000", "#472100", "#474700", "#324700", "#004700", "#00472c", "#004747", "#002747",
  "#000047", "#2e0047", "#470047", "#47002a",
  "#740000", "#743a00", "#747400", "#517400", "#007400", "#007449", "#007474", "#004074",
  "#000074", "#4b0074", "#740074", "#740045",
  "#b50000", "#b56300", "#b5b500", "#7db500", "#00b500", "#00b571", "#00b5b5", "#0063b5",
  "#0000b5", "#7d00b5", "#b500b5", "#b5006b",
  "#ff0000", "#ff8c00", "#ffff00", "#b2ff00", "#00ff00", "#00ffa0", "#00ffff", "#008cff",
  "#0000ff", "#a500ff", "#ff00ff", "#ff0098",
  "#ff5959", "#ffb459", "#ffff71", "#cfff60", "#6fff6f", "#65ffc9", "#6dffff", "#59b4ff",
  "#5959ff", "#c459ff", "#ff66ff", "#ff59bc",
  "#ff9c9c", "#ffd39c", "#ffff9c", "#e2ff9c", "#9cff9c", "#9cffdb", "#9cffff", "#9cd3ff",
  "#9c9cff", "#dc9cff", "#ff9cff", "#ff94d3",
  "#000000", "#131313", "#282828", "#363636", "#4d4d4d", "#656565", "#818181", "#9f9f9f",
  "#bcbcbc", "#e2e2e2", "#ffffff",
];

export interface FormatSegment {
  text: string;
  bold: boolean;
  italic: boolean;
  underline: boolean;
  strike: boolean;
  mono: boolean;
  reverse: boolean;
  fg: string | null;
  bg: string | null;
}

const CTRL = /[\x02\x03\x0f\x11\x16\x1d\x1e\x1f]/;

function colorOf(n: number): string | null {
  return n >= 0 && n < MIRC_COLORS.length ? MIRC_COLORS[n] : null;
}

/** Split text with mIRC control codes into styled segments. */
export function parseIrcFormat(input: string): FormatSegment[] {
  const out: FormatSegment[] = [];
  let st = {
    bold: false, italic: false, underline: false, strike: false, mono: false, reverse: false,
    fg: null as string | null, bg: null as string | null,
  };
  let buf = "";
  const flush = () => {
    if (buf) out.push({ text: buf, ...st });
    buf = "";
  };
  for (let i = 0; i < input.length; i++) {
    const ch = input[i];
    if (!CTRL.test(ch)) {
      buf += ch;
      continue;
    }
    flush();
    switch (ch) {
      case "\x02": st.bold = !st.bold; break;
      case "\x1d": st.italic = !st.italic; break;
      case "\x1f": st.underline = !st.underline; break;
      case "\x1e": st.strike = !st.strike; break;
      case "\x11": st.mono = !st.mono; break;
      case "\x16": st.reverse = !st.reverse; break;
      case "\x0f":
        st = { bold: false, italic: false, underline: false, strike: false, mono: false, reverse: false, fg: null, bg: null };
        break;
      case "\x03": {
        const m = /^(\d{1,2})(?:,(\d{1,2}))?/.exec(input.slice(i + 1));
        if (!m) {
          st.fg = null;
          st.bg = null;
          break;
        }
        i += m[0].length;
        st.fg = m[1] === "99" ? null : colorOf(Number(m[1]));
        if (m[2] !== undefined) st.bg = m[2] === "99" ? null : colorOf(Number(m[2]));
        break;
      }
    }
  }
  flush();
  return out;
}

/** Remove every formatting control code. */
export function stripFormat(input: string): string {
  return input.replace(/\x03(?:\d{1,2}(?:,\d{1,2})?)?|[\x02\x0f\x11\x16\x1d\x1e\x1f]/g, "");
}

const HOSTMASK_RE = /([^\s!@\x00-\x1f]+!~?[^\s@\x00-\x1f]+|~[^\s@\x00-\x1f]+)@([A-Za-z0-9:._-]+)/g;
const EMAIL_RE = /\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b/g;
const HOST_CONTEXT_RE =
  /(\b(?:found your hostname|your host is masked|host is now|connecting from|logged in from|last login from)[:\s(]+)([A-Za-z0-9._-]+\.[A-Za-z0-9.-]+|[0-9a-fA-F:]{4,})/gi;
const RDNS_RE = /\b[A-Za-z0-9-]*(?:\d{1,3}[-.]){3}\d{1,3}[A-Za-z0-9.-]*\.[A-Za-z]{2,}\b/g;
const IPV4_RE = /(?<![\d.])(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)(?![\d.])/g;
const IPV6_RE =
  /(?<![A-Fa-f0-9:])(?:(?:[0-9a-fA-F]{1,4}:){3,7}[0-9a-fA-F]{1,4}|(?:[0-9a-fA-F]{1,4}:){1,6}:(?:[0-9a-fA-F]{1,4}(?::[0-9a-fA-F]{1,4})*)?|::(?:[0-9a-fA-F]{1,4}:){0,5}[0-9a-fA-F]{1,4})(?![A-Fa-f0-9:])/g;

/** Redact IP addresses, reverse-DNS hostnames, IRC hostmasks, and emails for screen-sharing. */
export function redactForStream(input: string): string {
  return input
    .replace(HOSTMASK_RE, "$1@[host hidden]")
    .replace(EMAIL_RE, "[email hidden]")
    .replace(HOST_CONTEXT_RE, "$1[host hidden]")
    .replace(RDNS_RE, "[host hidden]")
    .replace(IPV4_RE, "[IP hidden]")
    .replace(IPV6_RE, "[IP hidden]");
}

export interface TextPart {
  text: string;
  url?: string;
}

const URL_RE = /\b(?:https?:\/\/|www\.)[^\s<>"'\x00-\x1f]+/gi;

/** Split text into plain and URL parts. Trailing punctuation is not part of a URL. */
export function splitUrls(text: string): TextPart[] {
  const parts: TextPart[] = [];
  let last = 0;
  for (const m of text.matchAll(URL_RE)) {
    let url = m[0];
    const start = m.index ?? 0;
    // Trim trailing punctuation, and an unbalanced closing bracket.
    for (;;) {
      const c = url[url.length - 1];
      if (/[.,;:!?'"*_]/.test(c)) url = url.slice(0, -1);
      else if (c === ")" && (url.match(/\(/g)?.length ?? 0) < (url.match(/\)/g)?.length ?? 0))
        url = url.slice(0, -1);
      else if (c === "]" && (url.match(/\[/g)?.length ?? 0) < (url.match(/\]/g)?.length ?? 0))
        url = url.slice(0, -1);
      else break;
    }
    if (!url) continue;
    if (start > last) parts.push({ text: text.slice(last, start) });
    parts.push({ text: url, url: /^www\./i.test(url) ? "https://" + url : url });
    last = start + url.length;
  }
  if (last < text.length) parts.push({ text: text.slice(last) });
  return parts;
}

// Deterministic nick colour: hash -> hue, tuned for a dark background.
export function nickHue(nick: string): number {
  let h = 5381;
  const s = nick.toLowerCase().replace(/[_\-|]+$/g, "");
  for (let i = 0; i < s.length; i++) h = ((h << 5) + h + s.charCodeAt(i)) | 0;
  return Math.abs(h) % 360;
}
export function nickColor(nick: string): string {
  return `hsl(${nickHue(nick)} 70% 68%)`;
}

/** Lighten very dark foreground colours so they stay readable on the dark theme. */
export function readable(hex: string): string {
  const n = parseInt(hex.slice(1), 16);
  const r = (n >> 16) & 255, g = (n >> 8) & 255, b = n & 255;
  const lum = (0.2126 * r + 0.7152 * g + 0.0722 * b) / 255;
  if (lum >= 0.15) return hex;
  const mix = (c: number) => Math.round(c + (255 - c) * 0.6);
  return `rgb(${mix(r)} ${mix(g)} ${mix(b)})`;
}

const pad = (n: number) => String(n).padStart(2, "0");
export function formatTime(ts: number): string {
  const d = new Date(ts);
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}
export function formatDateTime(ts: number): string {
  const d = new Date(ts);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
export function dayKey(ts: number): string {
  const d = new Date(ts);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

/** Compact age such as "3h ago", or a short date after a week. "—" if the time is unknown. */
export function formatAgo(ts: number | null | undefined, now = Date.now()): string {
  if (!ts) return "—";
  const min = Math.floor((now - ts) / 60_000);
  if (min < 1) return "just now";
  if (min < 60) return `${min}m ago`;
  if (min < 24 * 60) return `${Math.floor(min / 60)}h ago`;
  if (min < 7 * 24 * 60) return `${Math.floor(min / 60 / 24)}d ago`;
  const d = new Date(ts);
  const sameYear = d.getFullYear() === new Date(now).getFullYear();
  return d.toLocaleDateString(undefined, { month: "short", day: "numeric", year: sameYear ? undefined : "numeric" });
}

export function formatBytes(n: number | null | undefined): string {
  if (n == null || !Number.isFinite(n)) return "—";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let v = Math.max(0, n);
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v >= 100 || i === 0 ? v.toFixed(0) : v.toFixed(v >= 10 ? 1 : 2)} ${units[i]}`;
}

export function formatSpeed(bps: number): string {
  if (!bps || bps < 1) return "0 KB/s";
  if (bps >= 1024 * 1024) return `${(bps / 1024 / 1024).toFixed(2)} MB/s`;
  return `${(bps / 1024).toFixed(0)} KB/s`;
}

export function formatEta(sec: number | null | undefined): string {
  if (sec == null || !Number.isFinite(sec) || sec < 0) return "—";
  const s = Math.round(sec);
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), r = s % 60;
  if (h) return `${h}h ${pad(m)}m`;
  if (m) return `${m}m ${pad(r)}s`;
  return `${r}s`;
}

/** Parse "1.4G", "700 MB", "512K" into bytes (0 if unknown). */
export function parseSizeText(text: string | undefined): number {
  if (!text) return 0;
  const m = /([\d.]+)\s*([KMGT]?)i?B?/i.exec(text.trim());
  if (!m) return 0;
  const mult = { "": 1, K: 1024, M: 1024 ** 2, G: 1024 ** 3, T: 1024 ** 4 }[m[2].toUpperCase() as "" | "K" | "M" | "G" | "T"];
  return Math.round(parseFloat(m[1]) * mult) || 0;
}

export const isChannel = (t: string) => /^[#&+!]/.test(t);
