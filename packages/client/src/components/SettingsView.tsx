import { useEffect, useState } from "react";
import { AlertTriangle, Database, FileText, Filter, FolderOpen, KeyRound, Network, RefreshCw, RotateCcw, Save, Settings as SettingsIcon, SlidersHorizontal, Sparkles, Trash2, User } from "lucide-react";
import {
  CTCP_VERSION_PRESETS,
  DEFAULT_CTCP_VERSION,
  type PublicSettings,
  type Settings,
} from "@webircchat/shared";
import { api, BASE_PATH, type ServerConfig } from "../lib/api";
import { errText, openFirstRun, resetAll, setCustomFilters, setPrefs, setState, toast, useStore } from "../lib/store";
import { Btn, Card, Check, cx, Field, inputCls, Modal, PageHeader } from "./ui";

interface Draft {
  maxConcurrentDownloads: string;
  maxPerBot: string;
  speedLimitKBps: string;
  retryCount: string;
  requestTimeoutSec: string;
  autoAcceptPolicy: Settings["autoAcceptPolicy"];
  autoExtract: boolean;
  deleteArchiveAfterExtract: boolean;
  autoCloseBotChats: boolean;
  preferSslDcc: boolean;
  passiveDccEnabled: boolean;
  passivePortMin: string;
  passivePortMax: string;
  publicIp: string;
  defaultNick: string;
  defaultAltNick: string;
  defaultUsername: string;
  defaultRealname: string;
  ctcpVersion: string;
  defaultNickServEmail: string;
  defaultNickServPassword?: string;
  debugShowPasswords: boolean;
  debugLogEnabled: boolean;
  chatlogAutoExportOnClear: boolean;
  chatlogExcludeAnnounces: boolean;
  chatlogArchivePruned: boolean;
  chatRetentionDays: number;
  chatRetentionIncludeArchives: boolean;
  packSnapshotEnabled: boolean;
  packSnapshotTime: string;
  packMaxAgeDays: number;
}
const toDraft = (s: PublicSettings): Draft => ({
  maxConcurrentDownloads: String(s.maxConcurrentDownloads),
  maxPerBot: String(s.maxPerBot),
  speedLimitKBps: String(s.speedLimitKBps),
  retryCount: String(s.retryCount),
  requestTimeoutSec: String(s.requestTimeoutSec),
  autoAcceptPolicy: s.autoAcceptPolicy,
  autoExtract: !!s.autoExtract,
  deleteArchiveAfterExtract: !!s.deleteArchiveAfterExtract,
  autoCloseBotChats: s.autoCloseBotChats ?? true,
  preferSslDcc: !!s.preferSslDcc,
  passiveDccEnabled: s.passiveDccEnabled,
  passivePortMin: String(s.passivePortMin),
  passivePortMax: String(s.passivePortMax),
  publicIp: s.publicIp ?? "",
  defaultNick: s.defaultNick ?? "",
  defaultAltNick: s.defaultAltNick ?? "",
  defaultUsername: s.defaultUsername ?? "",
  defaultRealname: s.defaultRealname ?? "WebIRC",
  ctcpVersion: s.ctcpVersion ?? "",
  defaultNickServEmail: s.defaultNickServEmail ?? "",
  debugShowPasswords: !!s.debugShowPasswords,
  debugLogEnabled: !!s.debugLogEnabled,
  chatlogAutoExportOnClear: s.chatlogAutoExportOnClear ?? true,
  chatlogExcludeAnnounces: s.chatlogExcludeAnnounces ?? true,
  chatlogArchivePruned: s.chatlogArchivePruned ?? true,
  chatRetentionDays: s.chatRetentionDays ?? 0,
  chatRetentionIncludeArchives: s.chatRetentionIncludeArchives ?? false,
  packSnapshotEnabled: s.packSnapshotEnabled ?? true,
  packSnapshotTime: s.packSnapshotTime ?? "04:10",
  packMaxAgeDays: s.packMaxAgeDays ?? 0,
});

const POLICIES: { id: Settings["autoAcceptPolicy"]; label: string; hint: string }[] = [
  { id: "requested_only", label: "Requested packs only (Recommended)", hint: "Accept DCC offers only from packs you queued; prompt for anything else." },
  { id: "prompt", label: "Always prompt", hint: "Review every incoming DCC offer in Downloads, including requested packs." },
  { id: "all", label: "Auto-accept all", hint: "Accept every incoming DCC SEND. Only on networks you trust." },
];

const RETENTION = [
  { days: 0, label: "Off" },
  { days: 1, label: "1 day" },
  { days: 7, label: "1 week" },
  { days: 30, label: "1 month" },
  { days: 90, label: "3 months" },
];

const PACK_MAX_AGE = [
  { days: 0, label: "Off (default)" },
  { days: 30, label: "30 days" },
  { days: 60, label: "60 days" },
  { days: 90, label: "90 days" },
];

function CustomFilterEditor() {
  const saved = useStore((s) => s.customFilters);
  const [open, setOpen] = useState(false);
  /** Unsaved text. Without it, the editor follows changes from other tabs. */
  const [draft, setDraft] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const rules = (n: number) => `${n} rule${n === 1 ? "" : "s"}`;
  const run = async (load: () => ReturnType<typeof api.getCustomFilters>, done?: (count: number) => string) => {
    setBusy(true);
    try {
      const res = await load();
      setCustomFilters(res);
      setDraft(null);
      if (done) toast("success", done(res.count));
    } catch (e) {
      toast("error", errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="ml-6 rounded-lg border border-zinc-800 bg-zinc-950/60 p-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="flex items-center gap-1.5 text-xs font-medium text-zinc-200">
            <Filter size={13} className="text-amber-400" />
            <span>Custom channel filters</span>
            <span className="rounded bg-zinc-800 px-1.5 py-0.5 text-[11px] text-zinc-400">{rules(saved.count)}</span>
          </div>
          <div className="text-[11px] text-zinc-500">
            Plain text in <code className="text-zinc-400">/config/custom-filters.txt</code>. New matches stay in memory and are never saved to disk.
          </div>
        </div>
        <Btn kind="ghost" className="!px-2 !py-1 text-xs" aria-expanded={open} onClick={() => setOpen((o) => !o)}>
          {open ? "Hide list" : "Edit list"}
        </Btn>
      </div>
      {open && (
        <div className="mt-2.5 space-y-2 border-t border-zinc-800 pt-2.5">
          <textarea
            aria-label="Custom channel filters"
            rows={6}
            spellCheck={false}
            disabled={busy}
            placeholder={".:: #EXAMPLE ::. The Only Existing XDCC Channel\n!s\nnick:SpamBot"}
            className={cx(inputCls, "font-mono text-xs")}
            value={draft ?? saved.content}
            onChange={(e) => setDraft(e.target.value)}
          />
          <p className="text-[11px] text-zinc-500">
            One rule per line. Plain text matches any part of a channel message (3+ chars), <code>!cmd</code> (2+ chars, e.g. <code>!s</code>) matches a command at the start of a message, or <code>nick:</code> filters a sender (e.g. <code>nick:SpamBot</code>). Literal text — <code>#</code> and <code>:</code> work as-is.
          </p>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Btn kind="ghost" className="!px-2 !py-1 text-xs" disabled={busy} onClick={() => void run(api.getCustomFilters)}>
              <RefreshCw size={12} /> Reload from disk
            </Btn>
            <Btn
              kind="primary"
              className="!px-2.5 !py-1 text-xs"
              disabled={busy || draft === null}
              onClick={() => void run(() => api.saveCustomFilters(draft ?? ""), (n) => `Saved ${rules(n)}`)}
            >
              <Save size={12} /> {busy ? "Saving…" : "Save filters"}
            </Btn>
          </div>
        </div>
      )}
    </div>
  );
}

export function SettingsView() {
  const settings = useStore((s) => s.settings);
  const prefs = useStore((s) => s.prefs);
  const [draft, setDraft] = useState<Draft | null>(settings ? toDraft(settings) : null);
  const [customVersion, setCustomVersion] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const [confirmReset, setConfirmReset] = useState(false);
  const [resetting, setResetting] = useState(false);
  const [cfg, setCfg] = useState<ServerConfig | null>(null);
  const [pwOpen, setPwOpen] = useState(false);
  const [pwText, setPwText] = useState("");
  const [pwCount, setPwCount] = useState(0);
  const [pwDirty, setPwDirty] = useState(false);
  const [pwSaving, setPwSaving] = useState(false);

  const loadPasswords = async () => {
    try {
      const res = await api.getExtractPasswords();
      setPwText(res.content);
      setPwCount(res.count);
      setPwDirty(false);
    } catch {
      /* ignore */
    }
  };
  useEffect(() => {
    void loadPasswords();
  }, []);
  // Each enable starts a new debug file, so read its name again.
  useEffect(() => {
    api.config().then(setCfg, () => {});
  }, [settings?.debugLogEnabled]);
  useEffect(() => {
    if (settings && !dirty) {
      setDraft(toDraft(settings));
      setCustomVersion(false);
    }
  }, [settings, dirty]);

  // Auto-off can arrive while unrelated settings have unsaved edits.
  useEffect(() => {
    if (settings) setDraft((d) => d && { ...d, debugLogEnabled: settings.debugLogEnabled });
  }, [settings?.debugLogEnabled]);

  if (!draft || !settings) return <div className="p-6 text-zinc-500">Loading…</div>;
  const set = <K extends keyof Draft>(k: K, v: Draft[K]) => {
    setDraft({ ...draft, [k]: v });
    setDirty(true);
  };
  const defaultVersion = cfg?.defaultCtcpVersion || DEFAULT_CTCP_VERSION;
  // Empty follows the current release, so never save its name.
  const version = draft.ctcpVersion.trim() === defaultVersion ? "" : draft.ctcpVersion.trim();
  const isCustom = customVersion || (version !== "" && !CTCP_VERSION_PRESETS.some((p) => p.value === version));
  const savedPassword = settings.hasDefaultNickServPassword && draft.defaultNickServPassword === undefined;
  const num = (s: string) => (s.trim() === "" ? NaN : Number(s));

  const save = async () => {
    const body = {
      maxConcurrentDownloads: num(draft.maxConcurrentDownloads),
      maxPerBot: num(draft.maxPerBot),
      speedLimitKBps: num(draft.speedLimitKBps),
      retryCount: num(draft.retryCount),
      requestTimeoutSec: num(draft.requestTimeoutSec),
      autoAcceptPolicy: draft.autoAcceptPolicy,
      autoExtract: draft.autoExtract,
      deleteArchiveAfterExtract: draft.deleteArchiveAfterExtract,
      autoCloseBotChats: draft.autoCloseBotChats,
      preferSslDcc: draft.preferSslDcc,
      passiveDccEnabled: draft.passiveDccEnabled,
      passivePortMin: num(draft.passivePortMin),
      passivePortMax: num(draft.passivePortMax),
      publicIp: draft.publicIp.trim(),
      defaultNick: draft.defaultNick.trim(),
      defaultAltNick: draft.defaultAltNick.trim(),
      defaultUsername: draft.defaultUsername.trim() || settings.defaultUsername,
      defaultRealname: draft.defaultRealname.trim() || "WebIRC",
      ctcpVersion: version,
      defaultNickServEmail: draft.defaultNickServEmail.trim(),
      defaultNickServPassword: draft.defaultNickServPassword,
      debugShowPasswords: draft.debugShowPasswords,
      debugLogEnabled: draft.debugLogEnabled !== settings.debugLogEnabled ? draft.debugLogEnabled : undefined,
      chatlogAutoExportOnClear: draft.chatlogAutoExportOnClear,
      chatlogExcludeAnnounces: draft.chatlogExcludeAnnounces,
      chatlogArchivePruned: draft.chatlogArchivePruned,
      chatRetentionDays: draft.chatRetentionDays,
      chatRetentionIncludeArchives: draft.chatRetentionIncludeArchives,
      packSnapshotEnabled: draft.packSnapshotEnabled,
      packSnapshotTime: draft.packSnapshotTime,
      packMaxAgeDays: draft.packMaxAgeDays,
    };
    if (/\s/.test(body.defaultNick) || /\s/.test(body.defaultAltNick) || /\s/.test(body.defaultUsername)) {
      return toast("error", "Nick, alt nick and username must not contain spaces.");
    }
    const ints: (keyof Settings)[] = ["maxConcurrentDownloads", "maxPerBot", "retryCount", "requestTimeoutSec", "passivePortMin", "passivePortMax"];
    for (const k of ints) if (!Number.isInteger(body[k])) return toast("error", "Enter whole numbers for the numeric fields.");
    if (!(body.speedLimitKBps >= 0)) return toast("error", "Speed limit must be 0 or more.");
    if (body.passivePortMax < body.passivePortMin) return toast("error", "Port range max must be ≥ min.");
    if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(body.packSnapshotTime)) return toast("error", "Enter a snapshot time from 00:00 to 23:59.");
    setSaving(true);
    try {
      setState({ settings: await api.saveSettings(body) });
      setDirty(false);
      toast("success", "Settings saved");
    } catch (e) {
      toast("error", errText(e));
    } finally {
      setSaving(false);
    }
  };

  const numField = (label: string, k: keyof Draft, hint?: string, min = 0) => (
    <Field label={label} hint={hint}>
      <input className={inputCls} type="number" inputMode="numeric" min={min} value={draft[k] as string} onChange={(e) => set(k, e.target.value as never)} />
    </Field>
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHeader
        title="Settings"
        icon={<SettingsIcon size={18} />}
        subtitle="Download manager, DCC and interface"
      />
      <div className="min-h-0 flex-1 overflow-y-auto p-3 sm:p-5">
        <div className="mx-auto grid max-w-5xl gap-4 lg:grid-cols-2">
          <Card
            title="Default IRC identity"
            icon={<User size={16} className="text-emerald-400" />}
            actions={
              <Btn kind="ghost" className="!px-2.5 !py-1 text-xs" onClick={openFirstRun}>
                <Sparkles size={13} className="text-indigo-400" /> First-start setup guide
              </Btn>
            }
            className="lg:col-span-2"
          >
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
              <Field label="Default nick" hint="Used for new networks & irc:// links (random if blank)">
                <input className={inputCls} value={draft.defaultNick} onChange={(e) => set("defaultNick", e.target.value)} placeholder="e.g. pat" autoCapitalize="off" />
              </Field>
              <Field label="Alt nick" hint="Fallback if primary nick is taken">
                <input className={inputCls} value={draft.defaultAltNick} onChange={(e) => set("defaultAltNick", e.target.value)} placeholder="e.g. pat_" autoCapitalize="off" />
              </Field>
              <Field label="Username" hint="IRC ident username (alphanumeric, ≤9 chars recommended)">
                <input className={inputCls} value={draft.defaultUsername} onChange={(e) => set("defaultUsername", e.target.value)} placeholder="wirc1234" autoCapitalize="off" />
              </Field>
              <Field label="Real name" hint="Shown in /whois">
                <input className={inputCls} value={draft.defaultRealname} onChange={(e) => set("defaultRealname", e.target.value)} placeholder="WebIRC" />
              </Field>
            </div>
            <div className="mt-3 grid gap-3 sm:grid-cols-2">
              <Field
                label="CTCP VERSION reply"
                hint="Sent when an IRC server or channel bot queries your client version. Takes effect on next reconnect."
              >
                <div className="flex flex-col gap-2 sm:flex-row">
                  <select
                    aria-label="CTCP VERSION preset"
                    className={cx(inputCls, isCustom && "sm:w-44 sm:shrink-0")}
                    value={isCustom ? "__custom__" : version}
                    onChange={(e) => {
                      if (e.target.value === "__custom__") {
                        setCustomVersion(true);
                      } else {
                        setCustomVersion(false);
                        set("ctcpVersion", e.target.value);
                      }
                    }}
                  >
                    <option value="">{defaultVersion} (Default)</option>
                    {CTCP_VERSION_PRESETS.map((p) => (
                      <option key={p.value} value={p.value}>{p.label}</option>
                    ))}
                    <option value="__custom__">Custom…</option>
                  </select>
                  {isCustom && (
                    <input
                      className={inputCls}
                      value={draft.ctcpVersion}
                      onChange={(e) => {
                        setCustomVersion(true); // also while the text is empty or a preset
                        set("ctcpVersion", e.target.value);
                      }}
                      placeholder={defaultVersion}
                      aria-label="Custom CTCP VERSION"
                    />
                  )}
                </div>
              </Field>
            </div>
            <div className="mt-3 grid gap-3 sm:grid-cols-2">
              <Field label="Default NickServ email" hint="Optional">
                <input
                  className={inputCls}
                  type={prefs.streamerMode ? "password" : "email"}
                  placeholder="you@example.com"
                  value={draft.defaultNickServEmail}
                  onChange={(e) => set("defaultNickServEmail", e.target.value)}
                />
              </Field>
              <div className="flex items-start gap-2">
                <Field label="Default NickServ password" className="min-w-0 flex-1" hint={draft.defaultNickServPassword === "" ? "Save to clear the default. Network Perform commands are unchanged." : undefined}>
                  <input
                    className={inputCls}
                    type="password"
                    autoComplete="new-password"
                    placeholder={savedPassword ? "•••••••• (saved — type to replace)" : undefined}
                    value={draft.defaultNickServPassword ?? ""}
                    onChange={(e) => set("defaultNickServPassword", e.target.value || undefined)}
                  />
                </Field>
                {savedPassword && <Btn kind="dangerGhost" className="mt-5" onClick={() => set("defaultNickServPassword", "")}>Clear</Btn>}
              </div>
            </div>
          </Card>

          <Card title="Downloads" icon={<SlidersHorizontal size={16} className="text-emerald-400" />}>
            <div className="grid gap-3 sm:grid-cols-2">
              {numField("Max concurrent downloads", "maxConcurrentDownloads", undefined, 1)}
              {numField("Max concurrent per bot", "maxPerBot", undefined, 1)}
              {numField("Speed limit (KB/s)", "speedLimitKBps", "0 = unlimited, applied per transfer")}
              {numField("Retry count", "retryCount", "Automatic retries after a failure")}
              {numField("Request timeout (sec)", "requestTimeoutSec", "Wait for the bot to answer", 1)}
            </div>
            <div className="mt-4 space-y-2.5 border-t border-zinc-800 pt-3">
              <Check
                checked={draft.autoExtract}
                onChange={(v) => set("autoExtract", v)}
                label="Auto-extract archives on download complete"
                hint="Extracts .tar, .tar.gz/.tgz, .tar.bz2, .tar.xz, .rar (including multi-part & RAR-inside-TAR), .zip, and .7z inside /irc/incomplete, then moves the finished result to /irc/downloads."
              />
              <div className="space-y-2.5 pl-6">
                <Check
                  checked={draft.deleteArchiveAfterExtract}
                  onChange={(v) => set("deleteArchiveAfterExtract", v)}
                  disabled={!draft.autoExtract}
                  label="Delete source archive after successful extraction"
                  hint="Removes the downloaded archive (and nested RAR parts) only after extraction finishes cleanly with zero errors."
                />
                <div className={cx("rounded-lg border border-zinc-800 bg-zinc-950/60 p-2.5", !draft.autoExtract && "opacity-60")}>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5 text-xs font-medium text-zinc-200">
                        <KeyRound size={13} className="text-amber-400" />
                        <span>Archive passwords</span>
                        <span className="rounded bg-zinc-800 px-1.5 py-0.5 text-[11px] text-zinc-400">
                          {pwCount} saved
                        </span>
                      </div>
                      <div className="text-[11px] text-zinc-500">
                        Plain text in <code className="text-zinc-400">/config/extract-passwords.txt</code> — one password per line, no comments (passwords starting with <code>#</code> work literally).
                      </div>
                    </div>
                    <Btn kind="ghost" className="!px-2 !py-1 text-xs" onClick={() => setPwOpen((o) => !o)}>
                      {pwOpen ? "Hide list" : "Edit list"}
                    </Btn>
                  </div>
                  {pwOpen && (
                    <div className="mt-2.5 space-y-2 border-t border-zinc-800 pt-2.5">
                      {prefs.streamerMode ? (
                        <div className="rounded border border-purple-500/30 bg-purple-500/10 px-3 py-2 text-xs text-purple-200">
                          Archive passwords are hidden while Streamer mode is active.
                        </div>
                      ) : (
                        <>
                          <textarea
                            aria-label="Archive passwords"
                            rows={6}
                            spellCheck={false}
                            placeholder={"One password per line (blank lines ignored)\n#example_password"}
                            className={cx(inputCls, "font-mono text-xs")}
                            value={pwText}
                            onChange={(e) => {
                              setPwText(e.target.value);
                              setPwDirty(true);
                            }}
                          />
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <Btn kind="ghost" className="!px-2 !py-1 text-xs" onClick={() => void loadPasswords()}>
                              <RefreshCw size={12} /> Reload from disk
                            </Btn>
                            <Btn
                              kind="primary"
                              className="!px-2.5 !py-1 text-xs"
                              disabled={!pwDirty || pwSaving}
                              onClick={async () => {
                                setPwSaving(true);
                                try {
                                  const res = await api.saveExtractPasswords(pwText);
                                  setPwText(res.content);
                                  setPwCount(res.count);
                                  setPwDirty(false);
                                  toast("success", `Saved ${res.count} archive password${res.count === 1 ? "" : "s"}`);
                                } catch (e) {
                                  toast("error", errText(e));
                                } finally {
                                  setPwSaving(false);
                                }
                              }}
                            >
                              <Save size={12} /> {pwSaving ? "Saving…" : "Save passwords"}
                            </Btn>
                          </div>
                        </>
                      )}
                    </div>
                  )}
                </div>
              </div>
              <Check
                checked={draft.autoCloseBotChats}
                onChange={(v) => set("autoCloseBotChats", v)}
                label="Auto-close bot chats after completed transfer"
                hint="Hides the bot's PM from the sidebar once a download finishes cleanly (history stays saved; failed transfers stay open)"
              />
            </div>
          </Card>

          <Card title="DCC" icon={<Network size={16} className="text-indigo-400" />}>
            <div className="space-y-4">
              <fieldset className="space-y-2">
                <legend className="mb-1 text-xs font-medium uppercase tracking-wide text-zinc-400">Auto-accept policy</legend>
                {POLICIES.map((p) => (
                  <label key={p.id} className={cx("flex cursor-pointer items-start gap-2.5 rounded-lg border p-2.5 text-sm", draft.autoAcceptPolicy === p.id ? "border-indigo-500/60 bg-indigo-500/10" : "border-zinc-800 hover:bg-zinc-900")}>
                    <input type="radio" name="policy" checked={draft.autoAcceptPolicy === p.id} onChange={() => set("autoAcceptPolicy", p.id)} className="mt-1 accent-indigo-500" />
                    <span>
                      <span className="font-medium text-zinc-100">{p.label}</span>
                      <span className="block text-xs text-zinc-500">{p.hint}</span>
                    </span>
                  </label>
                ))}
              </fieldset>
              <Check
                checked={draft.preferSslDcc}
                onChange={(v) => set("preferSslDcc", v)}
                label="Prefer encrypted transfers (XDCC SSEND)"
                hint="Requests TLS-encrypted sends with 'xdcc ssend' and falls back to plain 'xdcc send' if a bot rejects it. Incoming DCC SSEND offers are always supported."
              />
              <Check checked={draft.passiveDccEnabled} onChange={(v) => set("passiveDccEnabled", v)} label="Passive / Reverse DCC" hint="Lets bots receive your connection instead — needs the port range below forwarded to this server." />
              <div className={cx("grid gap-3 sm:grid-cols-2", !draft.passiveDccEnabled && "opacity-60")}>
                {numField("Port range — min", "passivePortMin", undefined, 1)}
                {numField("Port range — max", "passivePortMax", undefined, 1)}
                <Field label="Public IP override" hint="Blank = auto-detect" className="sm:col-span-2">
                  <input
                    className={inputCls}
                    type={prefs.streamerMode ? "password" : "text"}
                    value={draft.publicIp}
                    onChange={(e) => set("publicIp", e.target.value)}
                    placeholder="auto-detect"
                  />
                </Field>
              </div>
            </div>
          </Card>

          <Card title="Interface" icon={<SlidersHorizontal size={16} className="text-sky-400" />}>
            <div className="space-y-3">
              <Check checked={prefs.monospace} onChange={(v) => setPrefs({ monospace: v })} label="Monospace chat font" hint="Classic mIRC / HexChat look. Synced via /config/ui.yml." />
              <Check checked={prefs.showEvents} onChange={(v) => setPrefs({ showEvents: v })} label="Show joins, parts, quits and nick changes" />
              <Check checked={prefs.hideAnnounces} onChange={(v) => setPrefs({ hideAnnounces: v })} label="Hide XDCC bot announce spam in channels" hint="Packs are still indexed for Search." />
              <Check checked={prefs.hideCustomFilters} onChange={(v) => setPrefs({ hideCustomFilters: v })} label="Hide custom filtered messages" hint="Matches rules in custom-filters.txt" />
              <CustomFilterEditor />
              <Check
                checked={prefs.streamerMode}
                onChange={(v) => setPrefs({ streamerMode: v })}
                label="Streamer mode (hide IPs, hostnames & emails)"
                hint="Masks IP addresses, reverse DNS hostnames, hostmasks, and email addresses across chat, NickServ, alerts, and settings."
              />
              <Check checked={prefs.userListOpen} onChange={(v) => setPrefs({ userListOpen: v })} label="Show user list in channels" />
              <div className="border-t border-zinc-800 pt-3">
                <Check
                  checked={draft.debugShowPasswords}
                  onChange={(v) => set("debugShowPasswords", v)}
                  label="Debug: temporarily show NickServ passwords in chat logs"
                  hint="In-memory overlay only (never saved to disk, never retroactive). Turning this off or restarting immediately masks them back to ********."
                />
                <Check
                  checked={draft.debugLogEnabled}
                  onChange={(v) => set("debugLogEnabled", v)}
                  label={"Debug: write PM & DCC trace log"}
                  hint="Logs direct messages, bot commands/replies, queue state and DCC connections (never channel chat; passwords always masked). Stops automatically at 5 MB with a notice in Alerts; each time you turn it on, a new dated file starts (debug-YYYY-MM-DD_HHMMSS.txt). Old files are kept until you delete them."
                />
                {settings.debugLogEnabled && (
                  <p className="mt-2 break-all rounded-md border border-sky-500/30 bg-sky-500/10 px-2.5 py-1.5 text-xs text-sky-200">
                    Debug trace log is active — writing to {cfg?.debugLogFile || "a new file"} (auto-stops at 5 MB).
                  </p>
                )}
                {settings.debugShowPasswords && (
                  <p className="mt-2 rounded-md border border-amber-500/30 bg-amber-500/10 px-2.5 py-1.5 text-xs text-amber-200">
                    Debug password overlay is currently active — disable and click Save when done troubleshooting.
                  </p>
                )}
              </div>
            </div>
          </Card>

          <Card title="Server paths" icon={<FolderOpen size={16} className="text-amber-400" />}>
            <dl className="space-y-2 text-sm">
              {[
                ["DOWNLOAD_DIR", cfg?.downloadDir],
                ["INCOMPLETE_DIR", cfg?.incompleteDir],
                ["CHATLOG_DIR", cfg?.chatlogDir],
                ["DEBUG_LOG_DIR", cfg?.debugLogDir],
                ["CONFIG_DIR", cfg?.configDir],
                ["BASE_PATH", cfg ? cfg.basePath || "/" : BASE_PATH || "/"],
              ].map(([k, v]) => (
                <div key={k} className="grid gap-0.5 sm:grid-cols-[9rem_1fr] sm:gap-3">
                  <dt className="font-mono text-xs text-zinc-500">{k}</dt>
                  <dd className="break-all font-mono text-xs text-zinc-200">{v || <span className="text-zinc-600">not reported by server</span>}</dd>
                </div>
              ))}
              {cfg?.authEnabled !== undefined && (
                <div className="grid gap-0.5 sm:grid-cols-[9rem_1fr] sm:gap-3">
                  <dt className="font-mono text-xs text-zinc-500">AUTHENTICATION</dt>
                  <dd className="text-xs">
                    {cfg.authEnabled && cfg.externalAuth ? (
                      <span className="font-medium text-emerald-300">
                        Internal ({cfg.authUsernameEnabled ? "AUTH_USERNAME + AUTH_PASSWORD" : "AUTH_PASSWORD"}) + External ({cfg.externalAuth})
                      </span>
                    ) : cfg.authEnabled ? (
                      <span className="font-medium text-emerald-300">
                        Internal auth ({cfg.authUsernameEnabled ? "AUTH_USERNAME + AUTH_PASSWORD" : "AUTH_PASSWORD"})
                      </span>
                    ) : cfg.externalAuth ? (
                      <span className="font-medium text-emerald-300">Externally secured ({cfg.externalAuth})</span>
                    ) : (
                      <div className="space-y-1">
                        <span className="font-medium text-amber-300">Not set (insecure)</span>
                        <p className="text-zinc-400">
                          Should be secured externally (e.g. Authelia or Nginx Basic Auth — set{" "}
                          <code className="text-zinc-300">EXTERNAL_AUTH</code>) or with built-in{" "}
                          <code className="text-zinc-300">AUTH_PASSWORD</code>.
                        </p>
                      </div>
                    )}
                  </dd>
                </div>
              )}
            </dl>
            <p className="mt-3 text-xs text-zinc-500">These are set with environment variables on the server and are read-only here.</p>
            <div className="mt-4 flex flex-wrap items-center justify-between gap-2 border-t border-zinc-800 pt-3">
              <div className="text-xs text-zinc-400">
                Need a clean slate? Reset all networks, history &amp; preferences and re-run setup.
              </div>
              <Btn kind="dangerGhost" className="!px-2.5 !py-1 text-xs" onClick={() => setConfirmReset(true)}>
                <Trash2 size={13} /> Factory reset…
              </Btn>
            </div>
          </Card>

          <Card title="Chatlogs & retention" icon={<FileText size={16} className="text-sky-400" />} className="lg:col-span-2">
            <p className="mb-3 text-xs text-zinc-500">
              Exported chatlogs are saved on the server in{" "}
              <code className="break-all text-zinc-300">{cfg?.chatlogDir || "CHATLOG_DIR"}</code>.
            </p>
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="space-y-2.5">
                <Check
                  checked={draft.chatlogAutoExportOnClear}
                  onChange={(v) => set("chatlogAutoExportOnClear", v)}
                  label="Auto-export chatlog (.txt) before clearing"
                  hint="Applies to Clear chat, /clear and auto-clear. When off, cleared messages are gone for good."
                />
                <Check
                  checked={draft.chatlogExcludeAnnounces}
                  onChange={(v) => set("chatlogExcludeAnnounces", v)}
                  label="Exclude XDCC bot announces from exported chatlogs"
                />
                <Check
                  checked={draft.chatlogArchivePruned}
                  onChange={(v) => set("chatlogArchivePruned", v)}
                  label="Archive pruned chat messages to .txt / .gz"
                  hint="Keeps messages beyond the history limit in text files. Scroll to the top of a chat to read them. When off, they are deleted."
                />
              </div>
              <div className="space-y-3">
                <Field label="Auto-clear messages (live) older than" hint="Checked daily in all channels and conversations. You stay in your channels.">
                  <select className={inputCls} value={draft.chatRetentionDays} onChange={(e) => set("chatRetentionDays", Number(e.target.value))}>
                    {RETENTION.map((r) => (
                      <option key={r.days} value={r.days}>{r.label}</option>
                    ))}
                    {/* The API accepts any number of days. */}
                    {!RETENTION.some((r) => r.days === draft.chatRetentionDays) && (
                      <option value={draft.chatRetentionDays}>{draft.chatRetentionDays} days</option>
                    )}
                  </select>
                </Field>
                <Check
                  checked={draft.chatRetentionIncludeArchives}
                  onChange={(v) => set("chatRetentionIncludeArchives", v)}
                  label="Include archives with auto-clear"
                  hint="Also removes .txt / .gz spillover archives older than the retention window during the daily sweep. Manual exports are kept."
                />
              </div>
            </div>
          </Card>

          <Card title="Pack index" icon={<Database size={16} className="text-emerald-400" />} className="lg:col-span-2">
            <p className="mb-3 text-xs text-zinc-500">
              Packs live in RAM, so announcements never write them to disk. They are always saved on a clean shutdown.
            </p>
            <div className="grid gap-4 sm:grid-cols-2">
              <Check
                checked={draft.packSnapshotEnabled}
                onChange={(v) => set("packSnapshotEnabled", v)}
                label="Daily pack index snapshot"
                hint="Limits what a crash or power cut can lose to one day. Skipped if nothing changed."
              />
              <Field label="Snapshot time" hint="In the server's time zone (TZ)">
                <input
                  className={inputCls}
                  type="time"
                  value={draft.packSnapshotTime}
                  // Old packs are removed at this time as well.
                  disabled={!draft.packSnapshotEnabled && !draft.packMaxAgeDays}
                  onChange={(e) => set("packSnapshotTime", e.target.value)}
                />
              </Field>
              <Field
                label="Remove unannounced packs after"
                hint="Archive bots can keep packs online for months without announcing them again, so Off is safest unless you want stale listings removed."
              >
                <select className={inputCls} value={draft.packMaxAgeDays} onChange={(e) => set("packMaxAgeDays", Number(e.target.value))}>
                  {PACK_MAX_AGE.map((r) => (
                    <option key={r.days} value={r.days}>{r.label}</option>
                  ))}
                  {/* The API accepts any number of days. */}
                  {!PACK_MAX_AGE.some((r) => r.days === draft.packMaxAgeDays) && (
                    <option value={draft.packMaxAgeDays}>{draft.packMaxAgeDays} days</option>
                  )}
                </select>
              </Field>
            </div>
          </Card>

          <div className="flex items-center justify-end gap-2 pt-1 lg:col-span-2">
            {dirty && (
              <Btn
                kind="ghost"
                onClick={() => {
                  setDraft(toDraft(settings));
                  setDirty(false);
                }}
              >
                <RotateCcw size={14} /> Reset
              </Btn>
            )}
            <Btn kind="primary" onClick={() => void save()} disabled={!dirty || saving}>
              <Save size={14} /> Save
            </Btn>
          </div>
        </div>
      </div>
      {confirmReset && (
        <Modal
          title="Factory reset webircchat?"
          onClose={() => !resetting && setConfirmReset(false)}
          dismissable={!resetting}
          footer={
            <>
              <Btn kind="outline" autoFocus disabled={resetting} onClick={() => setConfirmReset(false)}>
                Cancel
              </Btn>
              <Btn
                kind="danger"
                disabled={resetting}
                onClick={async () => {
                  setResetting(true);
                  const ok = await resetAll();
                  setResetting(false);
                  if (ok) setConfirmReset(false);
                }}
              >
                {resetting ? "Resetting…" : "Yes, reset everything"}
              </Btn>
            </>
          }
        >
          <div className="flex items-start gap-3 text-sm text-zinc-300">
            <AlertTriangle size={20} className="mt-0.5 shrink-0 text-red-400" />
            <div className="space-y-2">
              <p>
                This deletes all saved <strong>networks, chat history, alerts, pack index, pending download queue, and preferences</strong>{" "}
                in <code className="text-zinc-200">/config</code>, then launches the first-start setup guide.
              </p>
              <p className="text-xs text-zinc-400">
                Factory reset deletes <code>presets_manual.yml</code>. It keeps your downloads, <code>presets.yml</code>, <code>request-rules.yml</code>, <code>extract-passwords.txt</code> and <code>custom-filters.txt</code>.
              </p>
              <p className="text-xs text-zinc-400">
                For a full reset, empty or delete those files yourself.
              </p>
            </div>
          </div>
        </Modal>
      )}
    </div>
  );
}
