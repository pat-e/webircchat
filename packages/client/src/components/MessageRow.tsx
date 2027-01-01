import { memo, useRef, useState } from "react";
import { ArrowLeft, ArrowRight, Check, Download, Loader2, MessageSquare } from "lucide-react";
import { findChannelRequestRule, type ChannelRequestRule, type Message, type Pack } from "@webircchat/shared";
import { api } from "../lib/api";
import { formatTime, isChannel, nickColor } from "../lib/format";
import { channelRequestCommand, confirmDownloads, guard, sendChannelRequest, toast, useStore } from "../lib/store";
import { Formatted } from "./Formatted";
import { cx } from "./ui";

interface Props {
  m: Message;
  own: string;
  mono: boolean;
}

export const MessageRow = memo(function MessageRow({ m, own, mono }: Props) {
  const isOwn = !!own && m.fromNick.toLowerCase() === own.toLowerCase();
  const nick = m.fromNick;
  const nickEl = (
    <span className="font-semibold" style={{ color: isOwn ? "#6ee7b7" : nickColor(nick) }}>
      {nick}
    </span>
  );
  const channelMention = m.isMention && isChannel(m.target) && !isOwn;
  let body: React.ReactNode;
  let tone = "text-zinc-200";
  switch (m.type) {
    case "privmsg":
      body = (
        <>
          <span className="text-zinc-600">&lt;</span>
          {nickEl}
          <span className="text-zinc-600">&gt;</span> <Formatted text={m.text} />
        </>
      );
      break;
    case "action":
      tone = "text-fuchsia-300";
      body = (
        <>
          <span className="text-fuchsia-400">*</span> <span className="font-semibold">{nick}</span> <Formatted text={m.text} />
        </>
      );
      break;
    case "notice":
      tone = "text-amber-200/90";
      body = (
        <>
          <span className="text-amber-400/70">-</span>
          <span className="font-semibold" style={{ color: nick ? nickColor(nick) : undefined }}>
            {nick || "server"}
          </span>
          <span className="text-amber-400/70">-</span> <Formatted text={m.text} />
        </>
      );
      break;
    case "join":
      return <EventRow m={m} icon={<ArrowRight size={12} className="text-emerald-500/70" />}><b className="font-medium text-zinc-400">{nick}</b> joined</EventRow>;
    case "part":
      return (
        <EventRow m={m} icon={<ArrowLeft size={12} className="text-red-400/70" />}>
          <b className="font-medium text-zinc-400">{nick}</b> left{m.text && m.text !== "part" && <> (<Formatted text={m.text} />)</>}
        </EventRow>
      );
    case "quit":
      return (
        <EventRow m={m} icon={<ArrowLeft size={12} className="text-red-400/70" />}>
          <b className="font-medium text-zinc-400">{nick}</b> quit{m.text && m.text !== "quit" && <> (<Formatted text={m.text} />)</>}
        </EventRow>
      );
    case "nick":
      return (
        <EventRow m={m} icon={<ArrowRight size={12} className="text-sky-400/70" />}>
          <b className="font-medium text-zinc-400">{nick}</b> is now known as <b className="font-medium text-zinc-400">{m.text}</b>
        </EventRow>
      );
    case "topic":
      tone = "text-sky-300/90";
      body = (
        <>
          <span className="text-sky-400">★</span> {nick ? <><b>{nick}</b> set the topic: </> : "Topic: "}
          <Formatted text={m.text} />
        </>
      );
      break;
    case "error":
      tone = "text-red-400";
      body = <>⚠ <Formatted text={m.text} /></>;
      break;
    case "ctcp":
      tone = "text-sky-300/80";
      body = (
        <>
          <span className="text-sky-400">[CTCP]</span> {nick && <span className="font-semibold">{nick}: </span>}
          <Formatted text={m.text} />
        </>
      );
      break;
    default:
      tone = "text-zinc-400 italic";
      body = <Formatted text={m.text} />;
  }
  return (
    <div
      className={cx(
        "group flex gap-2 px-3 py-[2px] leading-relaxed hover:bg-zinc-900/60",
        mono ? "font-mono text-[13px]" : "text-sm",
        channelMention && "border-l-2 border-amber-400 bg-amber-400/10 pl-[10px]",
      )}
    >
      <time className="select-none pt-px font-mono text-[11px] tabular-nums text-zinc-600" dateTime={new Date(m.timestamp).toISOString()} title={new Date(m.timestamp).toLocaleString()}>
        {formatTime(m.timestamp)}
      </time>
      <div className="min-w-0 flex-1">
        <div className={cx("msg-text", tone)}>{body}</div>
        {m.detectedPacks.length > 0 && <PackChips m={m} />}
      </div>
    </div>
  );
});

function EventRow({ m, icon, children }: { m: Message; icon: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="flex gap-2 px-3 py-[1px] text-xs text-zinc-500">
      <time className="select-none font-mono text-[11px] tabular-nums text-zinc-700">{formatTime(m.timestamp)}</time>
      <span className="flex min-w-0 flex-1 items-center gap-1.5 [overflow-wrap:anywhere]">
        {icon}
        <span>{children}</span>
      </span>
    </div>
  );
}

const MAX_CHIPS = 8;

function PackChips({ m }: { m: Message }) {
  const [done, setDone] = useState<Record<string, boolean>>({});
  const [busy, setBusy] = useState<string | null>(null);
  // Stops a second click that comes before the button is disabled.
  const requests = useRef(new Set<string>());
  const netHost = useStore((s) => s.networks.find((n) => n.id === m.networkId)?.host);
  const channel = isChannel(m.target) ? m.target : "";
  const requestRules = useStore((s) => s.requestRules);
  const preferSslDcc = useStore((s) => s.settings?.preferSslDcc);
  const requestRule = findChannelRequestRule(netHost, channel, requestRules);
  const key = (p: Pack) => `${p.bot}#${p.packNumber}`;

  const queue = async (packs: Pack[]) => {
    setBusy(packs.length === 1 ? key(packs[0]) : "all");
    const items = packs.map(({ bot, packNumber, filename }) => ({ networkId: m.networkId, bot, packNumber, filename }));
    if (!(await confirmDownloads(items))) return setBusy(null);
    let ok = 0;
    for (const p of packs) {
      const t = await guard(api.enqueue(m.networkId, channel, p.bot, p.packNumber, p.filename));
      if (t) {
        ok++;
        setDone((d) => ({ ...d, [key(p)]: true }));
      }
    }
    setBusy(null);
    if (ok) toast("success", ok === 1 ? `Queued ${packs[0].bot} #${packs[0].packNumber}` : `Queued ${ok} packs`);
  };
  const requestInChannel = async (rule: ChannelRequestRule, p: Pack) => {
    const k = key(p);
    if (requests.current.has(k)) return;
    requests.current.add(k);
    setBusy(k);
    if (await sendChannelRequest(rule, { ...p, networkId: m.networkId, host: netHost })) setDone((d) => ({ ...d, [k]: true }));
    else requests.current.delete(k);
    setBusy(null);
  };
  const shown = m.detectedPacks.slice(0, MAX_CHIPS);
  const rest = m.detectedPacks.length - shown.length;
  const todo = m.detectedPacks.filter((p) => !done[key(p)]);
  return (
    <div className="mt-1 flex flex-wrap items-center gap-1.5">
      {shown.map((p) => {
        const k = key(p);
        const request = requestRule && channelRequestCommand(requestRule, p, preferSslDcc);
        return (
          <button
            key={k}
            disabled={!!busy || done[k]}
            onClick={() => void (requestRule ? requestInChannel(requestRule, p) : queue([p]))}
            title={
              requestRule && request
                ? `Send "${request.command}" in ${requestRule.requestChannel}`
                : [p.filename, p.size].filter(Boolean).join(" · ") || `Request pack #${p.packNumber} from ${p.bot}`
            }
            className={cx(
              "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 font-sans text-xs font-medium transition-colors",
              done[k] ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300" : "border-indigo-500/40 bg-indigo-500/10 text-indigo-200 hover:bg-indigo-500/25",
            )}
          >
            {busy === k ? (
              <Loader2 size={12} className="animate-spin" />
            ) : done[k] ? (
              <Check size={12} />
            ) : requestRule ? (
              <MessageSquare size={12} />
            ) : (
              <Download size={12} />
            )}
            {done[k] ? (request ? "Requested" : "Queued") : request ? request.prefix : "Queue"} #{p.packNumber}
            {p.bot.toLowerCase() !== m.fromNick.toLowerCase() && <span className="text-zinc-400">· {p.bot}</span>}
            {p.size && <span className="text-zinc-400">· {p.size}</span>}
          </button>
        );
      })}
      {rest > 0 && <span className="text-xs text-zinc-500">+{rest} more</span>}
      {!requestRule && m.detectedPacks.length > 1 && todo.length > 0 && (
        <button
          disabled={!!busy}
          onClick={() => void queue(todo)}
          className="inline-flex items-center gap-1 rounded-md border border-emerald-500/40 bg-emerald-500/10 px-2 py-0.5 font-sans text-xs font-medium text-emerald-200 hover:bg-emerald-500/25 disabled:opacity-50"
        >
          {busy === "all" ? <Loader2 size={12} className="animate-spin" /> : <Download size={12} />} Queue all {todo.length}
        </button>
      )}
    </div>
  );
}
