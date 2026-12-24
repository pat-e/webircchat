import { useEffect, useRef, type ReactNode } from "react";
import { AlertTriangle, CheckCircle2, Info, Menu, X } from "lucide-react";
import { dismissToast, setSidebarOpen, useStore } from "../lib/store";

export const cx = (...a: (string | false | null | undefined)[]) => a.filter(Boolean).join(" ");

export const btn = {
  base: "inline-flex items-center justify-center gap-1.5 rounded-md text-sm font-medium transition-colors disabled:opacity-50 disabled:pointer-events-none focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-indigo-400",
  primary: "bg-emerald-600 hover:bg-emerald-500 text-white px-3 py-1.5",
  indigo: "bg-indigo-600 hover:bg-indigo-500 text-white px-3 py-1.5",
  ghost: "text-zinc-300 hover:bg-zinc-800 hover:text-white px-2.5 py-1.5",
  outline: "border border-zinc-700 text-zinc-200 hover:bg-zinc-800 px-3 py-1.5",
  danger: "bg-red-600/90 hover:bg-red-500 text-white px-3 py-1.5",
  dangerGhost: "text-red-400 hover:bg-red-500/10 px-2.5 py-1.5",
  icon: "text-zinc-400 hover:text-white hover:bg-zinc-800 p-1.5 rounded-md",
};
export const Btn = ({ kind = "outline", className, ...p }: React.ButtonHTMLAttributes<HTMLButtonElement> & { kind?: keyof typeof btn }) => (
  <button type="button" {...p} className={cx(btn.base, btn[kind], className)} />
);

export const inputCls =
  "w-full rounded-md bg-zinc-950 border border-zinc-700 px-2.5 py-1.5 text-sm text-zinc-100 placeholder:text-zinc-600 focus:border-indigo-500 focus:outline-none focus:ring-1 focus:ring-indigo-500 disabled:opacity-50";

export function Field({ label, hint, children, className }: { label: string; hint?: string; children: ReactNode; className?: string }) {
  return (
    <label className={cx("block text-sm", className)}>
      <span className="mb-1 block text-xs font-medium uppercase tracking-wide text-zinc-400">{label}</span>
      {children}
      {hint && <span className="mt-1 block text-xs text-zinc-500">{hint}</span>}
    </label>
  );
}

export function Check({ checked, onChange, label, hint, disabled }: { checked: boolean; onChange: (v: boolean) => void; label: string; hint?: string; disabled?: boolean }) {
  return (
    <label className={cx("flex items-start gap-2.5 text-sm text-zinc-200", disabled ? "cursor-not-allowed opacity-50" : "cursor-pointer")}>
      <input
        type="checkbox"
        checked={checked}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
        className="mt-0.5 h-4 w-4 shrink-0 rounded border-zinc-600 bg-zinc-900 accent-emerald-500 disabled:cursor-not-allowed"
      />
      <span>
        {label}
        {hint && <span className="block text-xs text-zinc-500">{hint}</span>}
      </span>
    </label>
  );
}

export function Modal({
  title,
  onClose,
  children,
  footer,
  wide,
  extraWide,
  dismissable = true,
}: {
  title: string;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  wide?: boolean;
  extraWide?: boolean;
  dismissable?: boolean;
}) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && dismissable) onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose, dismissable]);
  return (
    <div
      className="fixed inset-0 z-50 flex items-end justify-center bg-black/70 p-0 backdrop-blur-sm sm:items-center sm:p-4"
      onMouseDown={(e) => e.target === e.currentTarget && dismissable && onClose()}
    >
      <div
        ref={ref}
        role="dialog"
        aria-modal="true"
        aria-label={title}
        className={cx(
          "flex max-h-[92vh] w-full flex-col rounded-t-xl border border-zinc-800 bg-zinc-900 shadow-2xl sm:rounded-xl",
          extraWide ? "sm:max-w-5xl" : wide ? "sm:max-w-3xl" : "sm:max-w-md",
        )}
      >
        <div className="flex items-center justify-between border-b border-zinc-800 px-4 py-3">
          <h2 className="text-base font-semibold text-white">{title}</h2>
          {dismissable && (
            <button type="button" onClick={onClose} className={btn.icon} aria-label="Close">
              <X size={18} />
            </button>
          )}
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto p-4">{children}</div>
        {footer && <div className="flex items-center justify-end gap-2 border-t border-zinc-800 px-4 py-3">{footer}</div>}
      </div>
    </div>
  );
}

export function Badge({ children, tone = "zinc", className, title }: { title?: string; children: ReactNode; tone?: "zinc" | "emerald" | "indigo" | "amber" | "red" | "sky"; className?: string }) {
  const tones = {
    zinc: "bg-zinc-800 text-zinc-300 border-zinc-700",
    emerald: "bg-emerald-500/10 text-emerald-300 border-emerald-500/30",
    indigo: "bg-indigo-500/10 text-indigo-300 border-indigo-500/30",
    amber: "bg-amber-500/10 text-amber-300 border-amber-500/30",
    red: "bg-red-500/10 text-red-300 border-red-500/30",
    sky: "bg-sky-500/10 text-sky-300 border-sky-500/30",
  };
  return <span title={title} className={cx("inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[11px] font-medium leading-none", tones[tone], className)}>{children}</span>;
}

export function ProgressBar({ value, active, tone = "emerald", className }: { value: number; active?: boolean; tone?: "emerald" | "indigo" | "amber"; className?: string }) {
  const pct = Math.max(0, Math.min(100, value));
  const colors = { emerald: "bg-emerald-500", indigo: "bg-indigo-500", amber: "bg-amber-500" };
  return (
    <div className={cx("h-2 w-full overflow-hidden rounded-full bg-zinc-800", className)} role="progressbar" aria-valuenow={Math.round(pct)} aria-valuemin={0} aria-valuemax={100}>
      <div className={cx("h-full rounded-full transition-[width] duration-500", colors[tone], active && "bar-active")} style={{ width: `${pct}%` }} />
    </div>
  );
}

export function Empty({ icon, title, children }: { icon: ReactNode; title: string; children?: ReactNode }) {
  return (
    <div className="flex flex-col items-center justify-center gap-2 px-6 py-12 text-center text-zinc-500">
      <div className="text-zinc-600">{icon}</div>
      <div className="text-sm font-medium text-zinc-300">{title}</div>
      {children && <div className="max-w-sm text-sm">{children}</div>}
    </div>
  );
}

export function Card({ title, icon, actions, children, className }: { title?: string; icon?: ReactNode; actions?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={cx("rounded-xl border border-zinc-800 bg-zinc-900/60", className)}>
      {title && (
        <header className="flex items-center justify-between gap-2 border-b border-zinc-800 px-4 py-2.5">
          <h3 className="flex items-center gap-2 text-sm font-semibold text-zinc-100">
            {icon}
            {title}
          </h3>
          {actions}
        </header>
      )}
      <div className="p-4">{children}</div>
    </section>
  );
}

export function Toasts() {
  const toasts = useStore((s) => s.toasts);
  return (
    <div className="pointer-events-none fixed bottom-16 right-3 z-[60] flex w-[min(24rem,calc(100vw-1.5rem))] flex-col gap-2 sm:bottom-4 sm:right-4" aria-live="polite">
      {toasts.map((t) => (
        <div
          key={t.id}
          className={cx(
            "toast-in pointer-events-auto flex items-start gap-2 rounded-lg border px-3 py-2 text-sm shadow-xl backdrop-blur",
            t.kind === "error" && "border-red-500/40 bg-red-950/90 text-red-100",
            t.kind === "success" && "border-emerald-500/40 bg-emerald-950/90 text-emerald-100",
            t.kind === "info" && "border-zinc-700 bg-zinc-900/95 text-zinc-100",
          )}
        >
          {t.kind === "error" ? <AlertTriangle size={16} className="mt-0.5 shrink-0" /> : t.kind === "success" ? <CheckCircle2 size={16} className="mt-0.5 shrink-0" /> : <Info size={16} className="mt-0.5 shrink-0" />}
          <span className="min-w-0 flex-1 break-words">{t.text}</span>
          <button type="button" onClick={() => dismissToast(t.id)} className="shrink-0 opacity-60 hover:opacity-100" aria-label="Dismiss">
            <X size={14} />
          </button>
        </div>
      ))}
    </div>
  );
}

export function PageHeader({ title, subtitle, actions, icon }: { title: string; subtitle?: string; actions?: ReactNode; icon?: ReactNode }) {
  return (
    <header className="flex items-center gap-3 border-b border-zinc-800 bg-zinc-950 px-3 py-2.5 sm:px-5">
      <button className="rounded p-1.5 text-zinc-300 hover:bg-zinc-800 lg:hidden" onClick={() => setSidebarOpen(true)} aria-label="Open menu">
        <Menu size={18} />
      </button>
      {icon && <span className="hidden text-zinc-500 sm:block">{icon}</span>}
      <div className="min-w-0">
        <h1 className="truncate text-base font-semibold text-white">{title}</h1>
        {subtitle && <p className="truncate text-xs text-zinc-500">{subtitle}</p>}
      </div>
      {actions && <div className="ml-auto flex items-center gap-2">{actions}</div>}
    </header>
  );
}
