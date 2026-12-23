import { useEffect, useState } from "react";
import { ArrowRight, Check, Copy, Info, MessageSquare } from "lucide-react";
import { formatChannelRequestCommand } from "@webircchat/shared";
import {
  closeChannelRequestHelper,
  openBuffer,
  requestFocus,
  sendText,
  setView,
  STATUS,
  toast,
  useStore,
} from "../lib/store";
import { Btn, inputCls, Modal } from "./ui";

export function ChannelRequestModal() {
  const helper = useStore((s) => s.channelRequestHelper);
  const networks = useStore((s) => s.networks);
  const netStates = useStore((s) => s.netStates);
  const settings = useStore((s) => s.settings);
  const [copied, setCopied] = useState(false);
  const [busy, setBusy] = useState(false);
  const [useSsl, setUseSsl] = useState(false);

  useEffect(() => {
    setCopied(false);
    setBusy(false);
    setUseSsl(false);
  }, [helper]);

  if (!helper) return null;

  const { rule, bot, packNumber, filename, host } = helper;
  const command = formatChannelRequestCommand(
    rule,
    { bot, packNumber, filename },
    { ssl: useSsl },
  );
  const net =
    (helper.networkId && networks.find((n) => n.id === helper.networkId)) ||
    networks.find((n) => n.host.toLowerCase() === host.toLowerCase());
  const ns = net ? netStates[net.id] : undefined;
  const connected = ns?.status === "connected";
  const existingChannel = ns?.buffers.find(
    (b) => b.joined && b.target.toLowerCase() === rule.requestChannel.toLowerCase(),
  );

  const copyCommand = async () => {
    try {
      await navigator.clipboard.writeText(command);
      setCopied(true);
      toast("success", "Command copied to clipboard");
    } catch {
      const el = document.createElement("textarea");
      el.value = command;
      el.style.position = "fixed";
      el.style.opacity = "0";
      document.body.appendChild(el);
      el.select();
      try {
        document.execCommand("copy");
        setCopied(true);
        toast("success", "Command copied to clipboard");
      } catch {
        toast("error", "Could not copy — select and copy the command manually.");
      }
      el.remove();
    }
  };

  const goToChannel = async () => {
    if (!net) return;
    if (existingChannel) {
      closeChannelRequestHelper();
      openBuffer(net.id, existingChannel.target);
      return;
    }
    if (!connected) {
      closeChannelRequestHelper();
      setView("chat");
      toast("info", `Connect to ${net.name} first, then join ${rule.requestChannel}.`);
      return;
    }
    setBusy(true);
    requestFocus(net.id, rule.requestChannel);
    closeChannelRequestHelper();
    await sendText(net.id, STATUS, `/join ${rule.requestChannel}`);
  };

  const sendFallback = async () => {
    if (!helper.fallbackQueue) return;
    setBusy(true);
    try {
      await helper.fallbackQueue();
      closeChannelRequestHelper();
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      title={`Manual request — ${rule.requestChannel}`}
      onClose={closeChannelRequestHelper}
      wide
      footer={
        <>
          {helper.fallbackQueue && (
            <Btn
              kind="ghost"
              className="mr-auto text-xs text-zinc-400"
              disabled={busy}
              onClick={() => void sendFallback()}
              title="Send a standard /msg <bot> xdcc send #<pack> request instead"
            >
              Try standard xdcc send anyway
            </Btn>
          )}
          <Btn kind="outline" onClick={closeChannelRequestHelper}>
            Close
          </Btn>
          {net && (
            <Btn kind="primary" disabled={busy} onClick={() => void goToChannel()}>
              <ArrowRight size={14} />
              {existingChannel
                ? `Go to ${existingChannel.target}`
                : connected
                  ? `Join & open ${rule.requestChannel}`
                  : `Open ${net.name}`}
            </Btn>
          )}
        </>
      }
    >
      <div className="space-y-4 text-sm text-zinc-300">
        <div className="flex items-start gap-2.5 rounded-lg border border-indigo-500/30 bg-indigo-500/10 p-3 text-xs text-indigo-200">
          <MessageSquare size={16} className="mt-0.5 shrink-0 text-indigo-400" />
          <div className="space-y-1">
            <p className="font-medium text-indigo-100">{rule.note}</p>
            <p className="text-indigo-200/80">
              Nothing is sent automatically so you can paste at your own pace: copy the command below, switch to{" "}
              <code className="text-white">{rule.requestChannel}</code>, and paste &amp; send it yourself.
            </p>
          </div>
        </div>

        <div className="space-y-1.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="text-xs font-medium uppercase tracking-wide text-zinc-400">
              Command to paste in {rule.requestChannel}
            </div>
            {rule.sslCommandPrefix && (
              <div className="inline-flex rounded-md border border-zinc-800 bg-zinc-950 p-0.5 text-xs">
                <button
                  type="button"
                  onClick={() => {
                    setUseSsl(false);
                    setCopied(false);
                  }}
                  className={`rounded px-2 py-0.5 transition-colors ${
                    !useSsl
                      ? "bg-zinc-800 font-medium text-white"
                      : "text-zinc-400 hover:text-zinc-200"
                  }`}
                >
                  {rule.commandPrefix}
                </button>
                <button
                  type="button"
                  title="Encrypted TLS transfer (active bots only — passive |P| bots require plain !get)"
                  onClick={() => {
                    setUseSsl(true);
                    setCopied(false);
                  }}
                  className={`rounded px-2 py-0.5 transition-colors ${
                    useSsl
                      ? "bg-emerald-600/30 font-medium text-emerald-300"
                      : "text-zinc-400 hover:text-zinc-200"
                  }`}
                >
                  {rule.sslCommandPrefix} (TLS)
                </button>
              </div>
            )}
          </div>
          <div className="flex items-center gap-2">
            <input
              readOnly
              value={command}
              aria-label="Manual request command"
              onFocus={(e) => e.currentTarget.select()}
              className={`${inputCls} font-mono text-xs text-emerald-300`}
            />
            <Btn kind={copied ? "outline" : "primary"} className="shrink-0" onClick={() => void copyCommand()}>
              {copied ? <Check size={14} className="text-emerald-400" /> : <Copy size={14} />}
              {copied ? "Copied" : "Copy"}
            </Btn>
          </div>
          <div className="text-xs text-zinc-500">
            Announced by <span className="text-zinc-300">{bot}</span> (#{packNumber}) in {helper.channel}
          </div>
        </div>

        {settings && settings.autoAcceptPolicy !== "all" && (
          <div className="flex items-start gap-2 rounded-lg border border-zinc-800 bg-zinc-950/60 p-2.5 text-xs text-zinc-400">
            <Info size={14} className="mt-0.5 shrink-0 text-amber-400" />
            <span>
              Your DCC policy is set to <strong className="text-zinc-200">{settings.autoAcceptPolicy === "prompt" ? "Always prompt" : "Requested packs only"}</strong>. When{" "}
              <strong className="text-zinc-200">{bot}</strong> sends the file, click{" "}
              <strong className="text-zinc-200">Accept</strong> on the incoming DCC offer in{" "}
              <strong className="text-zinc-200">Downloads</strong> (or change the policy in Settings).
            </span>
          </div>
        )}
      </div>
    </Modal>
  );
}
