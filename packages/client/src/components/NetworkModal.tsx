import { useState } from "react";
import { parseSmartPaste, type PublicNetwork } from "@webircchat/shared";
import { api, type NetworkInput } from "../lib/api";
import { errText, toast, useStore } from "../lib/store";
import { Btn, Check, Field, inputCls, Modal } from "./ui";

const PRESETS = [
  { id: "rizon", label: "Rizon", name: "Rizon", host: "irc.rizon.net", port: 6697, tls: true },
  { id: "libera", label: "Libera.Chat", name: "Libera.Chat", host: "irc.libera.chat", port: 6697, tls: true },
  { id: "abandoned", label: "Abandoned-IRC", name: "Abandoned-IRC", host: "irc.abandoned-irc.net", port: 6697, tls: true },
  { id: "abjects", label: "Abjects", name: "Abjects", host: "irc.abjects.net", port: 6697, tls: true },
  { id: "arabaphenix", label: "ArabaPhenix", name: "ArabaPhenix", host: "irc.arabaphenix.it", port: 6697, tls: true },
  { id: "coreirc", label: "CoreIRC", name: "CoreIRC", host: "irc.coreirc.net", port: 6697, tls: true },
  { id: "devilirc", label: "DevilIRC", name: "DevilIRC", host: "irc.devilirc.net", port: 6667, tls: false },
  { id: "ircfiles", label: "IRC-Files", name: "IRC-Files", host: "irc.irc-files.org", port: 6667, tls: false },
  { id: "irchighway", label: "IRCHighway", name: "IRCHighway", host: "irc.irchighway.net", port: 6697, tls: true },
  { id: "openjoke", label: "OpenJoke", name: "OpenJoke", host: "irc.openjoke.org", port: 6697, tls: true },
  { id: "pureirc", label: "PureIRC", name: "PureIRC", host: "irc.pureirc.com", port: 6697, tls: true },
  { id: "relaxedirc", label: "RelaxedIRC", name: "RelaxedIRC", host: "irc.relaxedirc.net", port: 6697, tls: true },
  { id: "scenep2p", label: "SceneP2P", name: "SceneP2P", host: "irc.scenep2p.net", port: 6697, tls: true },
  { id: "terrachat", label: "TerraChat", name: "TerraChat", host: "irc.terrachat.cl", port: 6697, tls: true },
  { id: "undernet", label: "UnderNet", name: "UnderNet", host: "irc.undernet.org", port: 6667, tls: false },
  { id: "williamgattone", label: "WilliamGattone", name: "WilliamGattone", host: "irc.williamgattone.it", port: 6697, tls: true },
  { id: "custom", label: "Custom…", name: "", host: "", port: 6697, tls: true },
];

const splitList = (s: string) => s.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean).map((c) => (/^[#&+!]/.test(c) ? c : "#" + c));

export function NetworkModal({ network, onClose }: { network?: PublicNetwork; onClose: () => void }) {
  const editing = !!network;
  const settings = useStore((s) => s.settings);
  const [preset, setPreset] = useState(editing ? "custom" : "rizon");
  const init = network ?? PRESETS[0];
  const [name, setName] = useState(network?.name ?? PRESETS[0].name);
  const [host, setHost] = useState(init.host);
  const [port, setPort] = useState(String(init.port));
  const [portTouched, setPortTouched] = useState(editing);
  const [tls, setTls] = useState(network?.tls ?? true);
  const [reject, setReject] = useState(network?.rejectUnauthorized ?? true);
  const [nick, setNick] = useState(network?.nick ?? settings?.defaultNick ?? "");
  const [altNick, setAltNick] = useState(network?.altNick ?? settings?.defaultAltNick ?? "");
  const [username, setUsername] = useState(network?.username ?? settings?.defaultUsername ?? "webirc");
  const [realname, setRealname] = useState(network?.realname ?? settings?.defaultRealname ?? "WebIRC");
  const [password, setPassword] = useState("");
  const [saslUser, setSaslUser] = useState(network?.saslUsername ?? "");
  const [saslPass, setSaslPass] = useState("");
  const [autoJoin, setAutoJoin] = useState((network?.autoJoin ?? []).join("\n"));
  const [perform, setPerform] = useState("");
  const [performTouched, setPerformTouched] = useState(false);
  const [autoConnect, setAutoConnect] = useState(network?.autoConnect ?? true);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [ircLink, setIrcLink] = useState("");

  const applyIrcLink = (raw: string) => {
    setIrcLink(raw);
    const { urls } = parseSmartPaste(raw);
    if (!urls.length) return;
    const u = urls[0];
    const matchedPreset = PRESETS.find((p) => p.host.toLowerCase() === u.host.toLowerCase());
    setPreset(matchedPreset ? matchedPreset.id : "custom");
    setName(matchedPreset ? matchedPreset.name : u.host.replace(/^irc\./i, ""));
    setHost(u.host);
    setPort(String(u.port));
    setTls(u.tls);
    setPortTouched(true);
    if (u.channels.length) setAutoJoin(u.channels.join("\n"));
  };

  const applyPreset = (id: string) => {
    setPreset(id);
    const p = PRESETS.find((x) => x.id === id)!;
    if (id !== "custom") {
      setName(p.name);
      setHost(p.host);
      setPort(String(p.port));
      setTls(p.tls);
      setPortTouched(false);
    }
  };
  const toggleTls = (v: boolean) => {
    setTls(v);
    if (!portTouched) setPort(v ? "6697" : "6667");
  };

  const save = async () => {
    setErr("");
    const portNum = Number(port);
    if (!host.trim() || /\s/.test(host)) return setErr("Enter a valid host name.");
    if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) return setErr("Port must be between 1 and 65535.");
    if (/\s/.test(nick.trim())) return setErr("Nick must not contain spaces.");
    if (/\s/.test(username.trim())) return setErr("Username must not contain spaces.");
    const body: NetworkInput = {
      name: name.trim() || host.trim(),
      host: host.trim(),
      port: portNum,
      tls,
      rejectUnauthorized: reject,
      altNick: altNick.trim(),
      username: username.trim() || "webirc",
      realname: realname.trim() || "WebIRC",
      saslUsername: saslUser.trim(),
      autoJoin: splitList(autoJoin),
      autoConnect,
    };
    if (nick.trim()) body.nick = nick.trim();
    // Secrets / perform commands are write-only: only send them when edited.
    if (!editing || password) body.password = password;
    if (!editing || saslPass) body.saslPassword = saslPass;
    if (!editing || performTouched) body.performCommands = perform.split(/\r?\n/).map((l) => l.trim()).filter(Boolean);
    setBusy(true);
    try {
      const saved = editing ? await api.updateNetwork(network!.id, body) : await api.createNetwork(body);
      toast("success", editing ? `Saved ${saved.name}. Reconnect to apply connection changes.` : `Added ${saved.name}`);
      onClose();
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      title={editing ? `Edit ${network!.name}` : "Add network"}
      onClose={onClose}
      wide
      footer={
        <>
          {err && <span className="mr-auto text-sm text-red-400">{err}</span>}
          <Btn kind="ghost" onClick={onClose}>
            Cancel
          </Btn>
          <Btn kind="primary" onClick={() => void save()} disabled={busy}>
            {busy ? "Saving…" : editing ? "Save changes" : "Add network"}
          </Btn>
        </>
      }
    >
      <form
        className="grid gap-4 sm:grid-cols-2"
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        {!editing && (
          <>
            <Field label="Paste irc:// link (optional)" hint="Auto-fills host, port, TLS, and channels from links like irc://irc.rizon.net/nibl" className="sm:col-span-2">
              <input
                className={inputCls}
                value={ircLink}
                onChange={(e) => applyIrcLink(e.target.value)}
                placeholder="irc://irc.rizon.net/nibl"
                autoCapitalize="off"
              />
            </Field>
            <Field label="Preset" className="sm:col-span-2">
              <select className={inputCls} value={preset} onChange={(e) => applyPreset(e.target.value)}>
                {PRESETS.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.label}
                    {p.host ? ` — ${p.host}:${p.port}` : ""}
                  </option>
                ))}
              </select>
            </Field>
          </>
        )}
        <Field label="Name">
          <input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder="My network" />
        </Field>
        <div className="grid grid-cols-[1fr_6rem] gap-2">
          <Field label="Host">
            <input className={inputCls} value={host} onChange={(e) => { setHost(e.target.value); setPreset("custom"); }} placeholder="irc.example.net" required />
          </Field>
          <Field label="Port">
            <input className={inputCls} inputMode="numeric" value={port} onChange={(e) => { setPort(e.target.value); setPortTouched(true); }} />
          </Field>
        </div>
        <div className="flex flex-wrap gap-x-6 gap-y-2 sm:col-span-2">
          <Check checked={tls} onChange={toggleTls} label="Use TLS" hint="Encrypted connection (default port 6697, otherwise 6667)" />
          <Check checked={reject} onChange={setReject} label="Reject unauthorized certificates" hint="Disable for self-signed servers" />
          <Check checked={autoConnect} onChange={setAutoConnect} label="Auto-connect on start" />
        </div>
        <Field label="Nick">
          <input className={inputCls} value={nick} onChange={(e) => setNick(e.target.value)} placeholder="random if empty" autoCapitalize="off" />
        </Field>
        <Field label="Alt nick">
          <input className={inputCls} value={altNick} onChange={(e) => setAltNick(e.target.value)} />
        </Field>
        <Field label="Username">
          <input className={inputCls} value={username} onChange={(e) => setUsername(e.target.value)} />
        </Field>
        <Field label="Real name">
          <input className={inputCls} value={realname} onChange={(e) => setRealname(e.target.value)} />
        </Field>
        <Field label="Server password" hint={editing ? "Leave blank to keep the stored password" : undefined}>
          <input type="password" className={inputCls} value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" />
        </Field>
        <div className="hidden sm:block" />
        <Field label="SASL username">
          <input className={inputCls} value={saslUser} onChange={(e) => setSaslUser(e.target.value)} autoComplete="off" />
        </Field>
        <Field label="SASL password" hint={editing ? "Leave blank to keep the stored password" : undefined}>
          <input type="password" className={inputCls} value={saslPass} onChange={(e) => setSaslPass(e.target.value)} autoComplete="new-password" />
        </Field>
        <Field label="Auto-join channels" hint="Comma or newline separated">
          <textarea className={inputCls + " h-24 font-mono"} value={autoJoin} onChange={(e) => setAutoJoin(e.target.value)} placeholder={"#channel\n#another"} />
        </Field>
        <Field label="Perform commands" hint={editing ? "One per line. Stored commands are hidden — typing here replaces them." : "One per line, run after connecting (e.g. /msg NickServ identify …)"}>
          <textarea
            className={inputCls + " h-24 font-mono"}
            value={perform}
            onChange={(e) => {
              setPerform(e.target.value);
              setPerformTouched(true);
            }}
            placeholder={editing ? "(unchanged)" : "/msg NickServ identify password"}
          />
        </Field>
        <button type="submit" className="hidden" />
      </form>
    </Modal>
  );
}
