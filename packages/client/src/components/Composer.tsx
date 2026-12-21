import { useEffect, useRef, useState } from "react";
import { nickServCredential } from "@webircchat/shared";
import { SendHorizontal } from "lucide-react";
import { COMMANDS, findCommand } from "../lib/commands";
import { isChannel } from "../lib/format";
import { bufKey, openBuffer, requestFocus, sendText, STATUS, toast, useStore } from "../lib/store";
import { cx } from "./ui";

interface Completion {
  start: number;
  after: string;
  list: string[];
  idx: number;
}

export function Composer({ networkId, target }: { networkId: string; target: string }) {
  const [text, setText] = useState("");
  const input = useRef<HTMLInputElement>(null);
  const history = useRef<string[]>([]);
  const histPos = useRef(0);
  const draft = useRef("");
  const comp = useRef<Completion | null>(null);
  const [sel, setSel] = useState(0);
  const users = useStore((s) => s.netStates[networkId]?.buffers.find((b) => b.target.toLowerCase() === target.toLowerCase())?.users);
  const status = useStore((s) => s.netStates[networkId]?.status ?? "disconnected");
  const own = useStore((s) => s.netStates[networkId]?.nick ?? "");
  const msgs = useStore((s) => s.messages[bufKey(networkId, target)]);

  useEffect(() => {
    setText("");
    comp.current = null;
    if (window.matchMedia?.("(pointer: fine)").matches) input.current?.focus();
  }, [networkId, target]);

  const direct = /^\/(?:msg|query|notice)\s+NickServ\s+/i.exec(text);
  const sensitive = direct
    ? nickServCredential.test(text.slice(direct[0].length))
    : /^NickServ$/i.test(target) && nickServCredential.test(text.replace(/^\/say\s+/i, ""));
  const cmdPrefix = /^\/(\w*)$/.exec(text);
  const matches = cmdPrefix ? COMMANDS.filter((c) => c.name.startsWith(cmdPrefix[1].toLowerCase())) : [];
  const popup = !!cmdPrefix && matches.length > 0 && !(matches.length === 1 && matches[0].name === cmdPrefix[1].toLowerCase());
  const typedCmd = /^\/(\w+)\s/.exec(text);
  const hint = typedCmd ? findCommand(typedCmd[1]) : undefined;

  const set = (v: string, caret?: number) => {
    setText(v);
    requestAnimationFrame(() => {
      const el = input.current;
      if (el && caret !== undefined) el.setSelectionRange(caret, caret);
    });
  };

  const tabComplete = () => {
    const el = input.current;
    if (!el) return;
    if (popup) {
      const c = matches[Math.min(sel, matches.length - 1)];
      set(`/${c.name} `, c.name.length + 2);
      return;
    }
    const caret = el.selectionStart ?? text.length;
    let c = comp.current;
    if (!c) {
      const word = /(\S+)$/.exec(text.slice(0, caret))?.[1];
      if (!word) return;
      const bare = word.replace(/^@/, "");
      const lower = bare.toLowerCase();
      const recent: string[] = [];
      for (let i = (msgs?.length ?? 0) - 1; i >= 0 && recent.length < 60; i--) {
        const n = msgs![i].fromNick;
        if (n && !recent.includes(n)) recent.push(n);
      }
      const pool = new Set<string>([...recent, ...(users ?? []).map((u) => u.nick)]);
      if (!isChannel(target)) pool.add(target);
      const ordered = [...recent.filter((n) => pool.has(n)), ...[...pool].filter((n) => !recent.includes(n)).sort((a, b) => a.localeCompare(b))];
      const list = ordered.filter((n) => n.toLowerCase().startsWith(lower) && n.toLowerCase() !== own.toLowerCase());
      if (!list.length) return;
      c = { start: caret - word.length, after: text.slice(caret), list, idx: -1 };
    }
    c.idx = (c.idx + 1) % c.list.length;
    const suffix = c.start === 0 ? ": " : " ";
    const next = text.slice(0, c.start) + c.list[c.idx] + suffix;
    comp.current = c;
    setText(next + c.after);
    requestAnimationFrame(() => input.current?.setSelectionRange(next.length, next.length));
  };

  const run = async (line: string): Promise<boolean> => {
    line = line.replace(/[\r\n\0]/g, " ");
    if (!line.trim()) return true;
    const cm = /^\/(\w+)(?:\s+(.*))?$/.exec(line);
    if (cm) {
      const cmd = cm[1].toLowerCase();
      const args = (cm[2] ?? "").trim();
      if (cmd === "help") {
        toast("info", COMMANDS.map((c) => c.usage).join("\n"));
        return true;
      }
      const needs = !args && ["join", "msg", "query", "nick", "whois", "notice", "xdcc", "raw", "kick", "mode"].includes(cmd);
      if (needs) {
        toast("error", `Usage: ${findCommand(cmd)?.usage ?? "/" + cmd}`);
        return false;
      }
      if (cmd === "join") requestFocus(networkId, args.split(/\s+/)[0].replace(/^(?![#&+!])/, "#"));
      if (cmd === "query") requestFocus(networkId, args.split(/\s+/)[0]);
      const ok = await sendText(networkId, target, line);
      if (!ok) return false;
      if (cmd === "xdcc") toast("success", "XDCC request queued — see Downloads");
      if (cmd === "part" && isChannel(target) && (!args || args.split(/\s+/)[0].toLowerCase() === target.toLowerCase())) openBuffer(networkId, STATUS);
      return true;
    }
    if (target === STATUS) {
      toast("error", "This is the status console — use /commands here (try /help).");
      return false;
    }
    return sendText(networkId, target, line);
  };

  const submit = async () => {
    const line = text;
    if (!line.trim()) return;
    const h = history.current;
    if (!sensitive && h[h.length - 1] !== line) h.push(line);
    if (h.length > 200) h.shift();
    histPos.current = h.length;
    comp.current = null;
    setText("");
    if (!(await run(line))) setText((cur) => cur || line);
  };

  const onKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Tab" && !e.shiftKey) {
      e.preventDefault();
      tabComplete();
      return;
    }
    if (e.key !== "Shift") comp.current = e.key === "Tab" ? comp.current : null;
    if (e.key === "Enter" && !e.nativeEvent.isComposing) {
      e.preventDefault();
      void submit();
    } else if (e.key === "Escape") {
      setText("");
    } else if (e.key === "ArrowUp" || e.key === "ArrowDown") {
      if (popup) {
        e.preventDefault();
        setSel((s) => (e.key === "ArrowUp" ? (s - 1 + matches.length) % matches.length : (s + 1) % matches.length));
        return;
      }
      const h = history.current;
      if (e.key === "ArrowUp" && histPos.current > 0) {
        e.preventDefault();
        if (histPos.current === h.length) draft.current = text;
        histPos.current--;
        set(h[histPos.current], h[histPos.current].length);
      } else if (e.key === "ArrowDown" && histPos.current < h.length) {
        e.preventDefault();
        histPos.current++;
        const v = histPos.current === h.length ? draft.current : h[histPos.current];
        set(v, v.length);
      }
    }
  };

  const onPaste = (e: React.ClipboardEvent<HTMLInputElement>) => {
    const pasted = e.clipboardData.getData("text");
    if (!/[\r\n]/.test(pasted)) return;
    const lines = pasted.split(/\r?\n/).filter((l) => l.trim());
    if (lines.length <= 1) return;
    e.preventDefault();
    if (lines.length > 5 && !window.confirm(`Send ${lines.length} separate lines to ${target === STATUS ? "the server" : target}?`)) return;
    void (async () => {
      for (const l of lines) if (!(await run(l))) break;
    })();
  };

  const disconnected = status !== "connected";
  return (
    <div className="relative border-t border-zinc-800 bg-zinc-950 px-3 pb-[max(0.5rem,env(safe-area-inset-bottom))] pt-2">
      {popup && (
        <div className="absolute inset-x-3 bottom-full mb-1 max-h-56 overflow-y-auto rounded-lg border border-zinc-700 bg-zinc-900 p-1 shadow-xl">
          {matches.map((c, i) => (
            <button
              key={c.name}
              onMouseDown={(e) => {
                e.preventDefault();
                set(`/${c.name} `, c.name.length + 2);
                input.current?.focus();
              }}
              className={cx("flex w-full items-baseline gap-3 rounded px-2 py-1 text-left text-sm", i === Math.min(sel, matches.length - 1) ? "bg-indigo-600/30" : "hover:bg-zinc-800")}
            >
              <code className="shrink-0 font-mono text-indigo-300">{c.usage}</code>
              <span className="truncate text-xs text-zinc-400">{c.help}</span>
            </button>
          ))}
        </div>
      )}
      {hint && !popup && (
        <div className="mb-1 truncate text-xs text-zinc-500">
          <code className="font-mono text-indigo-300">{hint.usage}</code> — {hint.help}
        </div>
      )}
      <div className="flex items-center gap-2">
        <input
          ref={input}
          type={sensitive ? "password" : "text"}
          value={text}
          onChange={(e) => {
            setText(e.target.value);
            setSel(0);
          }}
          onKeyDown={onKeyDown}
          onPaste={onPaste}
          autoComplete="off"
          autoCorrect="off"
          autoCapitalize="off"
          spellCheck={false}
          enterKeyHint="send"
          maxLength={400}
          placeholder={
            target === STATUS ? "Type a /command (e.g. /join #channel, /help)" : disconnected ? "Not connected — commands like /xdcc still work" : `Message ${target}  ·  Tab completes nicks, / for commands`
          }
          className="min-w-0 flex-1 rounded-lg border border-zinc-700 bg-zinc-900 px-3 py-2 text-sm text-zinc-100 placeholder:text-zinc-600 focus:border-indigo-500 focus:outline-none focus:ring-1 focus:ring-indigo-500"
        />
        <button
          onClick={() => void submit()}
          disabled={!text.trim()}
          className="grid h-9 w-9 shrink-0 place-items-center rounded-lg bg-emerald-600 text-white hover:bg-emerald-500 disabled:opacity-40"
          aria-label="Send"
        >
          <SendHorizontal size={16} />
        </button>
      </div>
    </div>
  );
}
