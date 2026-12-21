import { useEffect, useState } from "react";
import { ShieldAlert, Sparkles } from "lucide-react";
import { api } from "../lib/api";
import { closeFirstRun, errText, setPrefs, setState, toast, useStore } from "../lib/store";
import { Btn, Field, inputCls, Modal } from "./ui";

export function FirstRunModal() {
  const ready = useStore((s) => s.ready);
  const networks = useStore((s) => s.networks);
  const settings = useStore((s) => s.settings);
  const dismissed = useStore((s) => s.prefs.onboardingDismissed);
  const manualOpen = useStore((s) => s.firstRunOpen);
  const autoOpen = ready && !!settings && !dismissed && networks.length === 0 && !settings.defaultNick.trim();
  const visible = (manualOpen && !!settings) || autoOpen;

  const [nick, setNick] = useState("");
  const [altNick, setAltNick] = useState("");
  const [username, setUsername] = useState("");
  const [realname, setRealname] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  useEffect(() => {
    if (!visible || !settings) return;
    setNick(settings.defaultNick ?? "");
    setAltNick(settings.defaultAltNick ?? "");
    setUsername(/^wirc\d{4}$/.test(settings.defaultUsername) ? "" : (settings.defaultUsername ?? ""));
    setRealname(settings.defaultRealname && settings.defaultRealname !== "WebIRC" ? settings.defaultRealname : "");
    setEmail(settings.defaultNickServEmail ?? "");
    setPassword("");
    setErr("");
  }, [visible, settings]);

  if (!visible || !settings) return null;

  const skip = () => {
    closeFirstRun();
    if (!dismissed) setPrefs({ onboardingDismissed: true });
  };

  const save = async () => {
    const cleanNick = nick.trim();
    const cleanAlt = altNick.trim() || (cleanNick ? `${cleanNick}_` : "");
    const cleanUser =
      username.trim() ||
      (cleanNick ? cleanNick.toLowerCase().replace(/[^a-z0-9]/g, "").slice(0, 9) : "");
    if (cleanNick && /\s/.test(cleanNick)) return setErr("Nickname must not contain spaces.");
    if (cleanAlt && /\s/.test(cleanAlt)) return setErr("Alt nick must not contain spaces.");
    if (cleanUser && /\s/.test(cleanUser)) return setErr("Username must not contain spaces.");
    setErr("");
    setBusy(true);
    try {
      const patch: Record<string, string> = {};
      if (cleanNick) patch.defaultNick = cleanNick;
      if (cleanAlt) patch.defaultAltNick = cleanAlt;
      if (cleanUser) patch.defaultUsername = cleanUser;
      if (realname.trim()) patch.defaultRealname = realname.trim();
      if (email.trim()) patch.defaultNickServEmail = email.trim();
      if (password) patch.defaultNickServPassword = password;
      if (Object.keys(patch).length > 0) {
        const updated = await api.saveSettings(patch);
        setState({ settings: updated });
      }
      closeFirstRun();
      if (!dismissed) setPrefs({ onboardingDismissed: true });
      toast("success", cleanNick ? `Default identity saved as ${cleanNick}` : "Setup complete");
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      title="Welcome to webircchat — Quick setup"
      onClose={skip}
      dismissable={!busy}
      wide
      footer={
        <>
          {err && <span className="mr-auto text-sm text-red-400">{err}</span>}
          <Btn kind="ghost" disabled={busy} onClick={skip}>
            {manualOpen && !autoOpen ? "Cancel" : "Skip for now"}
          </Btn>
          <Btn kind="primary" disabled={busy} onClick={() => void save()}>
            {busy ? "Saving…" : nick.trim() || email.trim() || password ? "Save & continue" : "Continue"}
          </Btn>
        </>
      }
    >
      <div className="space-y-4">
        <div className="flex items-start gap-3 rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-100">
          <ShieldAlert size={18} className="mt-0.5 shrink-0 text-amber-400" />
          <div className="space-y-1">
            <p className="font-medium text-amber-200">Recommended: pick your own IRC nickname first</p>
            <p className="text-amber-100/80">
              Many IRC networks and XDCC channels automatically kick or flag random default nicks like{" "}
              <code className="text-amber-200">wirc1234</code> as scraper bots. Setting a personal nick here applies it
              to every network you add — completely optional, you can skip or change it anytime in Settings.
            </p>
          </div>
        </div>

        <form
          className="grid gap-3 sm:grid-cols-2"
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <Field label="Default nickname" hint="Used on new & Multi-connect networks">
            <input
              autoFocus
              className={inputCls}
              value={nick}
              onChange={(e) => setNick(e.target.value)}
              placeholder="e.g. alex"
              autoCapitalize="off"
            />
          </Field>
          <Field label="Alt nick (optional)" hint="Auto-fills as nick_ if left blank">
            <input
              className={inputCls}
              value={altNick}
              onChange={(e) => setAltNick(e.target.value)}
              placeholder={nick.trim() ? `${nick.trim()}_` : "e.g. alex_"}
              autoCapitalize="off"
            />
          </Field>
          <Field label="Username (optional)" hint="Ident username — auto-derived from nick if blank">
            <input
              className={inputCls}
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              placeholder={nick.trim() ? nick.trim().toLowerCase().replace(/[^a-z0-9]/g, "").slice(0, 9) : "e.g. alex"}
              autoCapitalize="off"
            />
          </Field>
          <Field label="Real name (optional)" hint="Shown in /whois">
            <input
              className={inputCls}
              value={realname}
              onChange={(e) => setRealname(e.target.value)}
              placeholder="e.g. Alex"
            />
          </Field>

          <div className="mt-1 border-t border-zinc-800 pt-3 sm:col-span-2">
            <div className="mb-2 flex items-center gap-1.5 text-xs font-medium text-zinc-400">
              <Sparkles size={13} className="text-indigo-400" />
              Optional NickServ &amp; SASL defaults (reused across networks)
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="Default NickServ email (optional)">
                <input
                  className={inputCls}
                  type="email"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  placeholder="you@example.com"
                />
              </Field>
              <Field label="Default NickServ password (optional)">
                <input
                  className={inputCls}
                  type="password"
                  autoComplete="new-password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  placeholder={settings.hasDefaultNickServPassword ? "•••••••• (saved — type to replace)" : "Optional"}
                />
              </Field>
            </div>
          </div>
          <button type="submit" className="hidden" />
        </form>
      </div>
    </Modal>
  );
}
