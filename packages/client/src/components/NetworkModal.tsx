import { useEffect, useState } from "react";
import { BUILTIN_NETWORK_PRESETS, parseSmartPaste, type NetworkPreset, type PublicNetwork } from "@webircchat/shared";
import { api, type NetworkInput } from "../lib/api";
import { errText, getState, openBuffer, requestFocus, sendText, setView, STATUS, toast, useStore } from "../lib/store";
import { Badge, Btn, Check, Field, inputCls, Modal } from "./ui";

const custom: NetworkPreset = { id: "custom", name: "", host: "", port: 6697, tls: true };

const hostKey = (host: string) => host.trim().toLowerCase();
const byName = (a: NetworkPreset, b: NetworkPreset) => a.name.localeCompare(b.name, undefined, { sensitivity: "base" });
const existingNetwork = (host: string) => getState().networks.find((n) => hostKey(n.host) === hostKey(host));
const networkCount = (n: number) => `${n} network${n === 1 ? "" : "s"}`;

const splitList = (s: string) => s.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean).map((c) => (/^[#&+!]/.test(c) ? c : "#" + c));

type Props = { network?: PublicNetwork; onClose: () => void };

export function NetworkModal(props: Props) {
  const [presets, setPresets] = useState<NetworkPreset[]>();
  useEffect(() => {
    if (props.network) return;
    let active = true;
    api.presets().then((result) => {
      if (!active) return;
      setPresets(Array.isArray(result.presets) ? result.presets : BUILTIN_NETWORK_PRESETS);
      if (result.warning) toast("error", result.warning);
    }).catch(() => {
      if (active) setPresets(BUILTIN_NETWORK_PRESETS);
    });
    return () => { active = false; };
  }, [props.network]);

  if (!props.network && !presets)
    return <Modal title="Add network" onClose={props.onClose}>Loading presets…</Modal>;
  return <NetworkForm {...props} presets={presets ?? []} />;
}

function NetworkForm({ network, onClose, presets: rawPresets }: Props & { presets: NetworkPreset[] }) {
  const editing = !!network;
  const settings = useStore((s) => s.settings);
  const networks = useStore((s) => s.networks);
  const netStates = useStore((s) => s.netStates);
  const [sortAlpha, setSortAlpha] = useState(true);
  const presets = sortAlpha ? rawPresets.slice().sort(byName) : rawPresets;
  const byHost = new Map(networks.map((n) => [hostKey(n.host), n]));
  const available = presets.filter((p) => !byHost.has(hostKey(p.host)));
  const [multi, setMulti] = useState(false);
  const [excluded, setExcluded] = useState(new Set<string>());
  // Presets can offer multiple ports for one host. Use the first checked variant.
  const selected = new Map<string, NetworkPreset>();
  for (const p of available) {
    const key = hostKey(p.host);
    if (!excluded.has(p.id) && !selected.has(key)) selected.set(key, p);
  }
  const [preset, setPreset] = useState(network ? "custom" : available[0]?.id ?? "custom");
  const init = network ?? available[0] ?? custom;
  const [name, setName] = useState(init.name);
  const [host, setHost] = useState(init.host);
  const [port, setPort] = useState(String(init.port));
  const [portTouched, setPortTouched] = useState(editing);
  const [tls, setTls] = useState(init.tls);
  const [reject, setReject] = useState(network?.rejectUnauthorized ?? ("rejectUnauthorized" in init ? init.rejectUnauthorized ?? false : false));
  const [nick, setNick] = useState(network?.nick ?? settings?.defaultNick ?? "");
  const [altNick, setAltNick] = useState(network?.altNick ?? settings?.defaultAltNick ?? "");
  const [username, setUsername] = useState(network?.username ?? settings?.defaultUsername ?? "");
  const [realname, setRealname] = useState(network?.realname ?? settings?.defaultRealname ?? "WebIRC");
  const [password, setPassword] = useState("");
  const [saslEnabled, setSaslEnabled] = useState(Boolean(network?.saslEnabled ?? network?.saslUsername));
  const [saslUseNickServ, setSaslUseNickServ] = useState(Boolean(network?.saslUseNickServ));
  const [saslUser, setSaslUser] = useState(network?.saslUsername ?? "");
  const [saslPass, setSaslPass] = useState("");
  const [autoJoin, setAutoJoin] = useState((init.autoJoin ?? []).join("\n"));
  const [perform, setPerform] = useState("");
  const [performTouched, setPerformTouched] = useState(false);
  const [autoConnect, setAutoConnect] = useState(network?.autoConnect ?? true);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [ircLink, setIrcLink] = useState("");
  const [linkedHost, setLinkedHost] = useState("");

  const existingByHost = !editing ? byHost.get(hostKey(host)) : undefined;
  const parsedChannels = splitList(autoJoin);
  const joinOnExisting =
    existingByHost && linkedHost === hostKey(host) && parsedChannels.length > 0
      ? existingByHost
      : undefined;
  const joinLabel =
    parsedChannels.length === 1
      ? `Join ${parsedChannels[0]} on ${joinOnExisting?.name}`
      : `Join ${parsedChannels.length} channels on ${joinOnExisting?.name}`;

  const applyIrcLink = (raw: string) => {
    setIrcLink(raw);
    setErr("");
    const { urls } = parseSmartPaste(raw);
    if (!urls.length) {
      setLinkedHost("");
      return;
    }
    const u = urls[0];
    const existing = byHost.get(hostKey(u.host));
    const matches = presets.filter((p) => hostKey(p.host) === hostKey(u.host));
    const matchedPreset = matches.find((p) => p.port === u.port) ?? matches[0];
    setPreset(matchedPreset ? matchedPreset.id : "custom");
    setName(existing ? existing.name : matchedPreset ? matchedPreset.name : u.host.replace(/^irc\./i, ""));
    setHost(u.host);
    setPort(String(existing ? existing.port : u.port));
    setTls(existing ? existing.tls : u.tls);
    setReject(existing ? existing.rejectUnauthorized : matchedPreset?.rejectUnauthorized ?? false);
    setPortTouched(true);
    setAutoJoin((u.channels.length ? u.channels : matchedPreset?.autoJoin ?? []).join("\n"));
    setLinkedHost(u.channels.length ? hostKey(u.host) : "");
  };

  const applyPreset = (id: string) => {
    setPreset(id);
    setLinkedHost("");
    const p = presets.find((x) => x.id === id) ?? custom;
    setName(p.name);
    setHost(p.host);
    setPort(String(p.port));
    setTls(p.tls);
    setReject(p.rejectUnauthorized ?? false);
    setPortTouched(false);
    setAutoJoin((p.autoJoin ?? []).join("\n"));
  };
  const toggleTls = (v: boolean) => {
    setTls(v);
    if (!portTouched) setPort(v ? "6697" : "6667");
  };

  const saveSelected = async () => {
    setBusy(true);
    // The server connects automatically and its state update may arrive after the response.
    let added = 0;
    let failed = 0;
    for (const p of selected.values()) {
      if (existingNetwork(p.host)) continue;
      try {
        await api.createNetwork({
          name: p.name, host: p.host.trim(), port: p.port, tls: p.tls,
          rejectUnauthorized: p.rejectUnauthorized ?? false, autoJoin: p.autoJoin ?? [], autoConnect,
          nick: settings?.defaultNick?.trim() || undefined,
          altNick: settings?.defaultAltNick?.trim() || undefined,
          username: settings?.defaultUsername?.trim() || undefined,
          realname: settings?.defaultRealname?.trim() || undefined,
        });
        added++;
      } catch {
        failed++;
      }
    }
    toast(failed ? "error" : "success", `Added ${networkCount(added)}${failed ? `, ${failed} failed` : ""}`);
    setBusy(false);
    onClose();
  };

  const save = async () => {
    if (busy) return;
    if (multi) return saveSelected();
    const existing = !editing && existingNetwork(host);
    if (existing) {
      if (linkedHost === hostKey(host) && parsedChannels.length > 0) {
        setErr("");
        setBusy(true);
        try {
          const ns = netStates[existing.id];
          const isConnected = ns?.status === "connected";
          const joinedBuffers = ns?.buffers.filter((b) => b.joined) ?? [];
          const toJoin = parsedChannels.filter(
            (ch) => !joinedBuffers.some((b) => b.target.toLowerCase() === ch.toLowerCase()),
          );
          if (isConnected) {
            if (toJoin.length) {
              requestFocus(existing.id, toJoin[0]);
              for (const ch of toJoin) {
                await sendText(existing.id, STATUS, `/join ${ch}`);
              }
              toast("success", `Joining ${toJoin.join(", ")} on ${existing.name}`);
            } else {
              const first = joinedBuffers.find(
                (b) => b.target.toLowerCase() === parsedChannels[0].toLowerCase(),
              );
              if (first) openBuffer(existing.id, first.target);
              toast("info", `Already in ${parsedChannels.join(", ")} on ${existing.name}`);
            }
          } else {
            const mergedAutoJoin = [...existing.autoJoin];
            for (const ch of parsedChannels) {
              if (!mergedAutoJoin.some((x) => x.toLowerCase() === ch.toLowerCase())) {
                mergedAutoJoin.push(ch);
              }
            }
            await api.updateNetwork(existing.id, { autoJoin: mergedAutoJoin });
            await api.connect(existing.id);
            requestFocus(existing.id, parsedChannels[0]);
            toast("success", `Connecting to ${existing.name} to join ${parsedChannels.join(", ")}`);
          }
          setView("chat");
          onClose();
        } catch (e) {
          setErr(errText(e));
        } finally {
          setBusy(false);
        }
        return;
      }
      return setErr(`Already added as "${existing.name}" (${existing.host}). Edit or reconnect it from the sidebar instead.`);
    }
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
      username: username.trim() || settings?.defaultUsername || undefined,
      realname: realname.trim() || "WebIRC",
      saslEnabled,
      saslUseNickServ: saslEnabled && saslUseNickServ,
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
      dismissable={!busy}
      wide
      footer={
        <>
          {!multi && err && <span className="mr-auto text-sm text-red-400">{err}</span>}
          <Btn kind="ghost" disabled={busy} onClick={onClose}>
            Cancel
          </Btn>
          <Btn kind="primary" onClick={() => void save()} disabled={busy || (multi && !selected.size)}>
            {busy ? "Saving…" : editing ? "Save changes" : multi
              ? `${autoConnect ? "Connect" : "Add"} ${networkCount(selected.size)}`
              : joinOnExisting
                ? joinLabel
                : "Add network"}
          </Btn>
        </>
      }
    >
      {!editing && presets.length > 0 && (
        <div className="mb-4 grid grid-cols-2 rounded-lg bg-zinc-950 p-1">
          <Btn kind={multi ? "ghost" : "indigo"} aria-pressed={!multi} disabled={busy} onClick={() => setMulti(false)}>
            Single network
          </Btn>
          <Btn kind={multi ? "indigo" : "ghost"} aria-pressed={multi} disabled={busy} onClick={() => setMulti(true)}>
            Multi-connect <Badge>{available.length}</Badge>
          </Btn>
        </div>
      )}
      {!editing && !settings?.defaultNick?.trim() && (!settings?.defaultUsername || /^(?:webirc|wirc\d{4})$/.test(settings.defaultUsername)) && (
        <div className="mb-4 flex flex-wrap items-center gap-2 rounded-lg border border-indigo-500/30 bg-indigo-500/10 px-3 py-2 text-xs text-indigo-200">
          <span className="min-w-0 flex-1">
            <strong>Tip:</strong> Want your own nick &amp; username applied across all new and Multi-connect networks? Set your <strong>Default IRC identity</strong> in Settings first.
          </span>
          <Btn
            kind="outline"
            className="shrink-0 !px-2.5 !py-1 text-xs"
            onClick={() => {
              onClose();
              setView("settings");
            }}
          >
            Open Settings
          </Btn>
        </div>
      )}
      {multi ? (
        <fieldset disabled={busy} className="min-w-0 space-y-3">
          <p className="text-sm text-zinc-400">Networks use the Default IRC identity from Settings (nick, username and real name).</p>
          <div className="flex flex-wrap items-center gap-2">
            <Btn kind="ghost" onClick={() => setExcluded(new Set())}>Select all</Btn>
            <Btn kind="ghost" onClick={() => setExcluded(new Set(available.map((p) => p.id)))}>Deselect all</Btn>
            <Btn
              kind="ghost"
              onClick={() => setSortAlpha((s) => !s)}
              title={sortAlpha ? "Switch to original presets.yml order" : "Sort alphabetically (A–Z)"}
            >
              Sort: {sortAlpha ? "A–Z" : "Manual / file"}
            </Btn>
            <div className="sm:ml-auto">
              <Check checked={autoConnect} onChange={setAutoConnect} label="Auto-connect on start" />
            </div>
          </div>
          <div className="max-h-[48vh] divide-y divide-zinc-800 overflow-y-auto rounded-lg border border-zinc-800">
            {presets.map((p) => {
              const existing = byHost.get(hostKey(p.host));
              const status = existing && netStates[existing.id]?.status;
              const connecting = status === "connecting" || status === "reconnecting";
              return (
                <label key={p.id} className={`flex items-center gap-3 p-3 text-sm ${existing ? "text-zinc-500" : "cursor-pointer hover:bg-zinc-800"}`}>
                  <input
                    type="checkbox"
                    className="h-4 w-4 shrink-0 accent-emerald-500"
                    disabled={!!existing}
                    checked={!existing && !excluded.has(p.id)}
                    onChange={(e) => {
                      const next = new Set(excluded);
                      if (e.target.checked) next.delete(p.id);
                      else next.add(p.id);
                      setExcluded(next);
                    }}
                  />
                  <span className="min-w-0 flex-1 break-words">
                    <span className="font-medium">{p.name}</span>{" "}
                    {p.language && <Badge tone="sky">{p.language}</Badge>}{" "}
                    {p.tls && <Badge>TLS</Badge>}
                    <span className="block text-xs text-zinc-400">{p.host}:{p.port} {p.autoJoin?.join(", ")}</span>
                  </span>
                  {existing && (status === "connected" ? <Badge tone="emerald">Connected</Badge>
                    : connecting ? <Badge tone="amber">Connecting</Badge> : <Badge>Added</Badge>)}
                </label>
              );
            })}
          </div>
        </fieldset>
      ) : (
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
              {joinOnExisting && (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-200 sm:col-span-2">
                  <span>
                    <strong>Already on {joinOnExisting.name}</strong> ({joinOnExisting.host}) — clicking{" "}
                    <strong>{joinLabel}</strong> will join directly on your existing connection instead of adding a duplicate server.
                  </span>
                </div>
              )}
              <Field label="Preset" className="sm:col-span-2">
                <select className={inputCls} value={preset} onChange={(e) => applyPreset(e.target.value)}>
                  {presets.map((p) => {
                    const existing = byHost.get(hostKey(p.host));
                    return (
                      <option key={p.id} value={p.id} disabled={!!existing}>
                        {p.name}{p.language ? ` [${p.language}]` : ""} — {p.host}:{p.port}
                        {existing && (netStates[existing.id]?.status === "connected" ? " — connected" : " — already added")}
                      </option>
                    );
                  })}
                  <option value="custom">Custom…</option>
                </select>
              </Field>
            </>
          )}
          <Field label="Name">
            <input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder="My network" />
          </Field>
          <div className="grid grid-cols-[1fr_6rem] gap-2">
            <Field label="Host">
              <input className={inputCls} value={host} onChange={(e) => { setHost(e.target.value); setPreset("custom"); setLinkedHost(""); }} placeholder="irc.example.net" required />
            </Field>
            <Field label="Port">
              <input className={inputCls} inputMode="numeric" value={port} onChange={(e) => { setPort(e.target.value); setPortTouched(true); }} />
            </Field>
          </div>
          <div className="flex flex-wrap gap-x-6 gap-y-2 sm:col-span-2">
            <Check checked={tls} onChange={toggleTls} label="Use TLS" hint="Encrypted connection (default port 6697, otherwise 6667)" />
            <Check checked={!reject} onChange={(v) => setReject(!v)} label="Accept self-signed certificates" hint="Allows TLS on IRC servers with self-signed certs (still encrypts traffic). Uncheck for strict CA verification." />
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
          <div className="space-y-3 rounded-lg border border-zinc-800 bg-zinc-950/60 p-3 sm:col-span-2">
            <Check
              checked={saslEnabled}
              onChange={(v) => {
                setSaslEnabled(v);
                if (v && !saslUser.trim() && settings?.hasDefaultNickServPassword) setSaslUseNickServ(true);
              }}
              label="Enable SASL"
              hint="Authenticate during login before joining channels (recommended on Libera.Chat and VPS/VM servers)."
            />
            {saslEnabled && (
              <div className="space-y-3 border-t border-zinc-800/80 pt-3">
                <Check
                  checked={saslUseNickServ}
                  onChange={setSaslUseNickServ}
                  label="Use NickServ credentials"
                  hint={
                    settings?.hasDefaultNickServPassword
                      ? `Uses this network's nick (${nick.trim() || "auto"}) and your saved Default NickServ password from Settings.`
                      : "Uses this network's nick and your Default NickServ password from Settings."
                  }
                />
                {saslUseNickServ && !settings?.hasDefaultNickServPassword && (
                  <p className="rounded-md border border-amber-500/30 bg-amber-500/10 px-2.5 py-1.5 text-xs text-amber-200">
                    No Default NickServ password is saved in Settings yet — save one in Settings, or uncheck to enter custom SASL credentials below.
                  </p>
                )}
                {!saslUseNickServ && (
                  <div className="grid gap-4 sm:grid-cols-2">
                    <Field label="SASL username">
                      <input className={inputCls} value={saslUser} onChange={(e) => setSaslUser(e.target.value)} autoComplete="off" />
                    </Field>
                    <Field label="SASL password" hint={editing ? "Leave blank to keep the stored password" : undefined}>
                      <input type="password" className={inputCls} value={saslPass} onChange={(e) => setSaslPass(e.target.value)} autoComplete="new-password" />
                    </Field>
                  </div>
                )}
              </div>
            )}
          </div>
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
      )}
    </Modal>
  );
}
