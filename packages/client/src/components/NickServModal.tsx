import { useEffect, useMemo, useRef, useState } from "react";
import { CheckCircle2, Clock } from "lucide-react";
import { parseWaitDurationSeconds, type NickServRequest } from "@webircchat/shared";
import { api } from "../lib/api";
import { bufKey, guard, loadHistory, markRead, requestFocus, sendText, setState, STATUS, useStore } from "../lib/store";
import { Formatted } from "./Formatted";
import { Btn, Check, cx, Field, inputCls, Modal } from "./ui";

const tabs = { register: "Register", verify: "Verify", identify: "Identify" };
const close = () => setState({ nickServModal: null });

export function NickServModal({ networkId, channel, reason }: { networkId: string; channel?: string; reason?: string }) {
  const net = useStore((s) => s.networks.find((n) => n.id === networkId));
  const ns = useStore((s) => s.netStates[networkId]);
  const settings = useStore((s) => s.settings);
  const streamerMode = useStore((s) => s.prefs.streamerMode);
  const [action, setAction] = useState<NickServRequest["action"]>("register");
  const [password, setPassword] = useState("");
  const [email, setEmail] = useState(settings?.defaultNickServEmail ?? "");
  const [useSaved, setUseSaved] = useState(true);
  const [savePerform, setSavePerform] = useState(true);
  const [saveAsDefault, setSaveAsDefault] = useState(!settings?.hasDefaultNickServPassword && !email);
  const [verification, setVerification] = useState("");
  const [busy, setBusy] = useState(false);
  const [unlocked, setUnlocked] = useState(false);
  const [autoRetry, setAutoRetry] = useState(false);
  const [now, setNow] = useState(() => Date.now());
  const autoSentFor = useRef<number | null>(null);
  const nsMessages = useStore((s) => s.messages[bufKey(networkId, "NickServ")]);

  const cooldown = useMemo(() => {
    if (!ns || ns.status !== "connected" || ns.identified) return null;
    const replies = nsMessages?.filter((m) => m.fromNick.toLowerCase() === "nickserv");
    const last = replies?.[replies.length - 1];
    if (!last) return null;
    const wait = parseWaitDurationSeconds(last.text);
    if (!wait) return null;
    const base =
      wait.kind === "nick" && ns.nickSince
        ? ns.nickSince
        : wait.kind === "connect" && ns.connectedAt
          ? ns.connectedAt
          : last.timestamp;
    const readyAt = Math.max(last.timestamp + 1000, base + (wait.seconds + 1) * 1000);
    return { readyAt, replyId: last.id, text: last.text };
  }, [ns, nsMessages]);

  const waitSec = cooldown ? Math.max(0, Math.ceil((cooldown.readyAt - now) / 1000)) : 0;

  useEffect(() => {
    if (!cooldown || cooldown.readyAt <= Date.now()) return;
    setNow(Date.now());
    const t = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(t);
  }, [cooldown?.replyId, cooldown?.readyAt]);

  const connected = ns?.status === "connected";
  const identified = connected && !!ns?.identified;
  const locked = identified && !unlocked;
  const useDefaultPassword = !!settings?.hasDefaultNickServPassword && useSaved;
  const register = action === "register";
  const verify = action === "verify";
  const canSend =
    !!net &&
    !!ns &&
    !!settings &&
    connected &&
    !busy &&
    !locked &&
    (verify ? Boolean(verification.trim()) : useDefaultPassword || Boolean(password.trim()));

  const submit = async () => {
    if (!canSend) return;
    const value = verification.trim();
    const input: NickServRequest = verify
      ? { action, ...(/^\/msg\s+NickServ\s+|^(?:VERIFY|CONFIRM)\s+/i.test(value) ? { rawCommand: value } : { code: value }) }
      : {
          action,
          ...(useDefaultPassword ? { useDefaultPassword } : { password }),
          savePerform,
          ...(register && { email: email.trim(), saveAsDefault }),
        };
    setBusy(true);
    const sent = await guard(api.nickServ(networkId, input), "Command sent. Check the NickServ replies below.");
    setBusy(false);
    if (sent) {
      setPassword("");
      setVerification("");
      if (register && saveAsDefault) {
        setUseSaved(true);
        setSaveAsDefault(false);
      }
    }
  };

  useEffect(() => {
    if (!cooldown || waitSec > 0 || !autoRetry || !canSend) return;
    if (autoSentFor.current === cooldown.replyId) return;
    autoSentFor.current = cooldown.replyId;
    setAutoRetry(false);
    void submit();
  }, [cooldown?.replyId, waitSec, autoRetry, canSend]);

  if (!net || !ns || !settings) return null;

  const retry = async () => {
    if (!channel) return;
    requestFocus(networkId, channel);
    if (await sendText(networkId, STATUS, `/join ${channel}`)) close();
  };

  return (
    <Modal
      title={`NickServ Helper — ${net.name}`}
      onClose={close}
      footer={
        <>
          {channel && <Btn className="mr-auto min-w-0 break-all" disabled={!connected || busy} onClick={() => void retry()}>Retry /join {channel}</Btn>}
          <Btn kind="ghost" onClick={close}>Close</Btn>
        </>
      }
    >
      <div className="space-y-4">
        <div className="space-y-1 text-sm text-zinc-300">
          <p>{connected ? <>Connected as <strong className="text-emerald-300">{ns.nick}</strong></> : "Network disconnected"}</p>
          {reason && <p className="break-words text-xs text-zinc-400">{channel} {reason}</p>}
          {identified && (
            <div className="mt-2 flex items-start gap-2 rounded-lg border border-emerald-500/30 bg-emerald-500/10 p-2.5 text-xs text-emerald-200">
              <CheckCircle2 size={15} className="mt-0.5 shrink-0 text-emerald-400" />
              <div className="min-w-0 flex-1">
                <strong>Already identified on {net.name}.</strong> You don't need to register, verify, or identify again.
              </div>
              {locked && (
                <button type="button" onClick={() => setUnlocked(true)} className="shrink-0 text-emerald-300 underline hover:text-white">
                  Unlock
                </button>
              )}
            </div>
          )}
          {!identified && register && /^wirc\d{4}$/.test(ns.nick) && (
            <p className="text-amber-300">You're currently using a random nick — consider changing it with <code>/nick YourNick</code> before registering!</p>
          )}
        </div>
        <div className={cx("flex rounded-lg bg-zinc-950 p-1", locked && "opacity-50")} role="group" aria-label="NickServ action">
          {(Object.keys(tabs) as (keyof typeof tabs)[]).map((key) => (
            <button key={key} aria-pressed={action === key} disabled={busy || locked} onClick={() => setAction(key)}
              className={cx("flex-1 rounded-md py-1.5 text-sm font-medium disabled:cursor-not-allowed", action === key ? "bg-zinc-800 text-white" : "text-zinc-400 hover:text-white")}>
              {tabs[key]}
            </button>
          ))}
        </div>
        <form onSubmit={(e) => { e.preventDefault(); void submit(); }}>
          <fieldset disabled={busy || locked} className={cx("min-w-0 space-y-3", locked && "opacity-50")}>
            {verify ? (
              <Field label="Verification code or command" hint="Paste the code or the full /msg NickServ VERIFY command from your email.">
                <input className={inputCls} type="password" autoComplete="off" value={verification} onChange={(e) => setVerification(e.target.value)} />
              </Field>
            ) : (
              <>
                {settings.hasDefaultNickServPassword && (
                  <Check checked={useSaved} onChange={setUseSaved} label="Use saved default password (••••••••)" />
                )}
                {!useDefaultPassword && (
                  <Field label="NickServ password">
                    <input className={inputCls} type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />
                  </Field>
                )}
                {register && (
                  <Field label="Email (optional)" hint="Required by most networks, optional on some">
                    <input className={inputCls} type={streamerMode ? "password" : "email"} placeholder="you@example.com" value={email} onChange={(e) => setEmail(e.target.value)} />
                  </Field>
                )}
                <Check checked={savePerform} onChange={setSavePerform} label={register ? "Auto-identify on future reconnects (save to Perform commands)" : "Save to Perform commands"} />
                {register && <Check checked={saveAsDefault} onChange={setSaveAsDefault} label="Save password / email as defaults in Settings" />}
              </>
            )}
            {waitSec > 0 && !locked && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 p-2.5 text-xs text-amber-200">
                <span className="flex items-center gap-1.5">
                  <Clock size={14} className="shrink-0 text-amber-400" />
                  <span>
                    Server cooldown: ready in <strong className="tabular-nums">{waitSec}s</strong>
                  </span>
                </span>
                <label className="flex cursor-pointer items-center gap-1.5 text-amber-100">
                  <input
                    type="checkbox"
                    className="accent-amber-400"
                    checked={autoRetry}
                    onChange={(e) => setAutoRetry(e.target.checked)}
                  />
                  Auto-send when ready
                </label>
              </div>
            )}
            <Btn kind="primary" type="submit" className="w-full" disabled={!canSend || (waitSec > 0 && autoRetry)}>
              {waitSec > 0 && autoRetry
                ? `Auto-sending in ${waitSec}s…`
                : waitSec > 0
                  ? `Send ${verify ? "Verification" : tabs[action]} (ready in ${waitSec}s)`
                  : `Send ${verify ? "Verification" : tabs[action]}`}
            </Btn>
          </fieldset>
        </form>
        <NickServReplies networkId={networkId} />
      </div>
    </Modal>
  );
}

function NickServReplies({ networkId }: { networkId: string }) {
  const key = bufKey(networkId, "NickServ");
  const messages = useStore((s) => s.messages[key]);
  const loaded = useStore((s) => s.history[key]?.loaded);
  const unread = useStore((s) => s.netStates[networkId]?.buffers.find((b) => b.target.toLowerCase() === "nickserv")?.unread);
  const offline = useStore((s) => s.offline);
  const log = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!loaded) void loadHistory(networkId, "NickServ");
  }, [networkId, loaded, offline]);
  useEffect(() => {
    if (unread) markRead(networkId, "NickServ");
  }, [networkId, unread, offline]);
  useEffect(() => {
    if (log.current) log.current.scrollTop = log.current.scrollHeight;
  }, [messages]);
  const replies = messages?.filter((m) => m.fromNick.toLowerCase() === "nickserv").slice(-12);
  return (
    <section>
      <h3 className="mb-1.5 text-xs font-medium uppercase tracking-wide text-zinc-400">Live NickServ Replies</h3>
      <div ref={log} role="log" className="max-h-40 min-h-16 space-y-2 overflow-y-auto break-words rounded-lg border border-zinc-800 bg-zinc-950 p-3 text-sm text-zinc-200">
        {replies?.length ? replies.map((m) => <p key={m.id}><Formatted text={m.text} /></p>) : <p className="text-zinc-500">Waiting for NickServ…</p>}
      </div>
    </section>
  );
}
