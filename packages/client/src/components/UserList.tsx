import { useMemo, useState } from "react";
import { Download, MessageSquare, Search, UserSearch, X } from "lucide-react";
import type { User } from "@webircchat/shared";
import { api } from "../lib/api";
import { isChannel, nickColor } from "../lib/format";
import { errText, requestFocus, sendText, toast, useStore } from "../lib/store";
import { Btn, cx, Field, inputCls, Modal } from "./ui";

const GROUPS: { prefix: string; label: string; tone: string }[] = [
  { prefix: "@", label: "Ops", tone: "text-emerald-400" },
  { prefix: "%", label: "Half-ops", tone: "text-sky-400" },
  { prefix: "+", label: "Voice", tone: "text-amber-400" },
  { prefix: "", label: "Users", tone: "text-zinc-500" },
];

export function UserList({ networkId, target, onClose }: { networkId: string; target: string; onClose: () => void }) {
  const users = useStore((s) => s.netStates[networkId]?.buffers.find((b) => b.target.toLowerCase() === target.toLowerCase())?.users);
  const own = useStore((s) => s.netStates[networkId]?.nick ?? "");
  const [filter, setFilter] = useState("");
  const [open, setOpen] = useState<string | null>(null);
  const [pack, setPack] = useState<User | null>(null);

  const grouped = useMemo(() => {
    const f = filter.trim().toLowerCase();
    const list = (users ?? []).filter((u) => !f || u.nick.toLowerCase().includes(f));
    return GROUPS.map((g) => ({
      ...g,
      users: list.filter((u) => (u.prefix || "") === g.prefix).sort((a, b) => a.nick.localeCompare(b.nick, undefined, { sensitivity: "base" })),
    })).filter((g) => g.users.length);
  }, [users, filter]);

  const pm = (u: User) => {
    setOpen(null);
    requestFocus(networkId, u.nick);
    void sendText(networkId, target, `/query ${u.nick}`);
    onClose();
  };
  const whois = async (u: User) => {
    setOpen(null);
    if (await sendText(networkId, target, `/whois ${u.nick}`)) toast("info", `WHOIS ${u.nick} sent — the reply appears in *status`);
  };

  return (
    <div className="flex h-full w-full flex-col bg-zinc-950">
      <div className="flex items-center gap-2 border-b border-zinc-800 px-3 py-2.5">
        <span className="text-sm font-semibold text-zinc-100">Users</span>
        <span className="rounded-full bg-zinc-800 px-2 text-xs text-zinc-400">{users?.length ?? 0}</span>
        <button className="ml-auto rounded p-1 text-zinc-400 hover:bg-zinc-800 lg:hidden" onClick={onClose} aria-label="Close user list">
          <X size={16} />
        </button>
      </div>
      <div className="relative border-b border-zinc-800 p-2">
        <Search size={14} className="pointer-events-none absolute left-4 top-1/2 -translate-y-1/2 text-zinc-500" />
        <input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="Filter users…" className={cx(inputCls, "pl-8")} />
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto py-1">
        {grouped.length === 0 && <p className="px-4 py-6 text-center text-sm text-zinc-600">{users?.length ? "No matches" : "No users"}</p>}
        {grouped.map((g) => (
          <div key={g.prefix || "u"} className="mb-1">
            <div className={cx("px-3 pb-0.5 pt-2 text-[11px] font-semibold uppercase tracking-wider", g.tone)}>
              {g.label} — {g.users.length}
            </div>
            {g.users.map((u) => {
              const isOpen = open === u.nick;
              const isMe = u.nick.toLowerCase() === own.toLowerCase();
              return (
                <div key={u.nick}>
                  <button
                    onClick={() => setOpen(isOpen ? null : u.nick)}
                    className={cx("flex w-full items-center gap-1.5 px-3 py-1 text-left text-sm hover:bg-zinc-900", isOpen && "bg-zinc-900")}
                  >
                    <span className={cx("w-3 text-center font-mono text-xs font-bold", g.tone)}>{u.prefix}</span>
                    <span className={cx("truncate", isMe && "font-semibold")} style={{ color: isMe ? "#6ee7b7" : nickColor(u.nick) }}>
                      {u.nick}
                    </span>
                  </button>
                  {isOpen && (
                    <div className="flex flex-col gap-0.5 bg-zinc-900 px-3 pb-2 pt-0.5">
                      {!isMe && (
                        <button className="flex items-center gap-2 rounded px-2 py-1 text-left text-xs text-zinc-300 hover:bg-zinc-800" onClick={() => pm(u)}>
                          <MessageSquare size={13} /> Open PM
                        </button>
                      )}
                      <button className="flex items-center gap-2 rounded px-2 py-1 text-left text-xs text-zinc-300 hover:bg-zinc-800" onClick={() => void whois(u)}>
                        <UserSearch size={13} /> Whois
                      </button>
                      {!isMe && (
                        <button
                          className="flex items-center gap-2 rounded px-2 py-1 text-left text-xs text-emerald-300 hover:bg-zinc-800"
                          onClick={() => {
                            setOpen(null);
                            setPack(u);
                          }}
                        >
                          <Download size={13} /> Request XDCC pack…
                        </button>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        ))}
      </div>
      {pack && <PackPrompt networkId={networkId} channel={isChannel(target) ? target : ""} bot={pack.nick} onClose={() => setPack(null)} />}
    </div>
  );
}

function PackPrompt({ networkId, channel, bot, onClose }: { networkId: string; channel: string; bot: string; onClose: () => void }) {
  const [n, setN] = useState("");
  const [busy, setBusy] = useState(false);
  const go = async () => {
    const num = Number(n.replace(/^#/, ""));
    if (!Number.isInteger(num) || num < 1) return toast("error", "Enter a pack number, e.g. 42");
    setBusy(true);
    try {
      await api.enqueue(networkId, channel, bot, num);
      toast("success", `Queued ${bot} #${num}`);
      onClose();
    } catch (e) {
      toast("error", errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Modal
      title={`Request pack from ${bot}`}
      onClose={onClose}
      footer={
        <>
          <Btn kind="ghost" onClick={onClose}>
            Cancel
          </Btn>
          <Btn kind="primary" onClick={() => void go()} disabled={busy || !n}>
            <Download size={14} /> Queue
          </Btn>
        </>
      }
    >
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void go();
        }}
      >
        <Field label="Pack number" hint={`Sends "xdcc send #N" to ${bot}. The download appears in Downloads.`}>
          <input autoFocus className={inputCls} inputMode="numeric" value={n} onChange={(e) => setN(e.target.value)} placeholder="#42" />
        </Field>
      </form>
    </Modal>
  );
}

