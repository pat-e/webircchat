import { useState } from "react";
import { KeyRound } from "lucide-react";
import { Btn, Field, inputCls, Modal } from "./ui";
import { errText, login } from "../lib/store";

export function LoginModal() {
  const [pw, setPw] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    if (!pw) return;
    setBusy(true);
    setErr("");
    try {
      if (!(await login(pw))) setErr("Wrong password.");
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Modal title="Sign in" onClose={() => {}} dismissable={false}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void submit();
        }}
        className="space-y-4"
      >
        <div className="flex items-center gap-3 text-sm text-zinc-400">
          <span className="grid h-10 w-10 place-items-center rounded-full bg-emerald-500/10 text-emerald-400">
            <KeyRound size={20} />
          </span>
          This server is password protected. Enter the access password to continue.
        </div>
        <Field label="Password">
          <input autoFocus type="password" className={inputCls} value={pw} onChange={(e) => setPw(e.target.value)} autoComplete="current-password" />
        </Field>
        {err && <p className="text-sm text-red-400">{err}</p>}
        <Btn kind="primary" type="submit" disabled={busy || !pw} className="w-full">
          {busy ? "Checking…" : "Sign in"}
        </Btn>
      </form>
    </Modal>
  );
}
