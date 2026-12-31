// Keep this file in line with the server's internal/parser/filters.go.

/** Keeps a stray character from hiding everything. */
const MIN_TEXT = 3;
/** Allows 1-letter IRC commands like !s or !g, which only match at the start of a message. */
const MIN_COMMAND = 2;
const FORMATTING = /\x03\d{0,2}(?:,\d{1,2})?|\x04(?:[\da-fA-F]{6}(?:,[\da-fA-F]{6})?)?|[\x00-\x1f\x7f]/g;

/** Compiled rules of custom-filters.txt. */
export interface CustomFilterRules {
  nicks: ReadonlySet<string>;
  commands: readonly string[];
  texts: readonly string[];
  /** Distinct active rules. */
  count: number;
}

const trimRule = (s: string) => s.replace(/^[ \t]+|[ \t]+$/g, "");
const matchCommand = (trimmed: string, cmd: string) =>
  trimmed.startsWith(cmd) && (trimmed.length === cmd.length || trimmed[cmd.length] === " ");
/** IRC compares nicks without regard to ASCII case. */
const asciiLower = (s: string) => s.replace(/[A-Z]/g, (c) => c.toLowerCase());
/** Like Go, lower each character on its own. toLowerCase() looks at the context of some, such as a final sigma. */
const lower = (s: string) =>
  /^[\x00-\x7f]*$/.test(s) ? s.toLowerCase() : Array.from(s, (c) => String.fromCodePoint(c.toLowerCase().codePointAt(0)!)).join("");
const filterText = (s: string) => lower(s.replace(FORMATTING, ""));

/** Reads one literal rule per line. There are no comments. */
export function parseCustomFilters(content: string): CustomFilterRules {
  const nicks = new Set<string>();
  const commands = new Set<string>();
  const texts = new Set<string>();
  for (const raw of content.replace(/^\ufeff/, "").split(/[\r\n]+/)) {
    const line = trimRule(raw);
    if (/^nick:/i.test(line)) {
      let nick = trimRule(line.slice(5));
      if (nick.length >= 2 && nick.startsWith("<") && nick.endsWith(">")) {
        nick = trimRule(nick.slice(1, -1));
      }
      if (nick) nicks.add(asciiLower(nick));
      continue;
    }
    const text = trimRule(filterText(line));
    if (text.startsWith("!")) {
      if (Array.from(text).length >= MIN_COMMAND) commands.add(text);
    } else if (Array.from(text).length >= MIN_TEXT) {
      texts.add(text);
    }
  }
  return { nicks, commands: [...commands], texts: [...texts], count: nicks.size + commands.size + texts.size };
}

/** Reports whether a rule hides a channel message. The caller has to exclude the user's own messages. */
export function matchesCustomFilter(
  rules: CustomFilterRules,
  m: { target: string; type: string; fromNick: string; text: string; isSearchReply?: boolean },
): boolean {
  if (!rules.count || m.isSearchReply || !/^[#&]/.test(m.target)) return false;
  if (m.type !== "privmsg" && m.type !== "notice" && m.type !== "action") return false;
  if (rules.nicks.has(asciiLower(m.fromNick))) return true;
  if (!rules.commands.length && !rules.texts.length) return false;
  const text = filterText(m.text);
  if (rules.commands.length) {
    const trimmed = text.replace(/^ +/, "");
    if (rules.commands.some((cmd) => matchCommand(trimmed, cmd))) return true;
  }
  return rules.texts.some((rule) => text.includes(rule));
}
