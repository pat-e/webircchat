import { memo, useMemo, type CSSProperties } from "react";
import { parseIrcFormat, readable, splitUrls } from "../lib/format";

/** Render IRC text: mIRC colours/styles plus clickable URLs. */
export const Formatted = memo(function Formatted({ text }: { text: string }) {
  const nodes = useMemo(() => {
    // Fast path: no control codes.
    const segs = /[\x02\x03\x0f\x11\x16\x1d\x1e\x1f]/.test(text) ? parseIrcFormat(text) : null;
    if (!segs) return linkify(text, "t");
    return segs.map((s, i) => {
      const style: CSSProperties = {};
      const fg = s.reverse ? (s.bg ?? "#18181b") : s.fg && !s.bg ? readable(s.fg) : s.fg;
      const bg = s.reverse ? (s.fg ?? "#d4d4d8") : s.bg;
      if (fg) style.color = fg;
      if (bg) style.backgroundColor = bg;
      const deco = [s.underline && "underline", s.strike && "line-through"].filter(Boolean).join(" ");
      if (deco) style.textDecoration = deco;
      if (s.bold) style.fontWeight = 700;
      if (s.italic) style.fontStyle = "italic";
      if (s.mono) style.fontFamily = "var(--font-mono)";
      const styled = Object.keys(style).length > 0;
      const inner = linkify(s.text, String(i));
      return styled ? (
        <span key={i} style={style} className={bg ? "rounded-[2px] px-[1px]" : undefined}>
          {inner}
        </span>
      ) : (
        <span key={i}>{inner}</span>
      );
    });
  }, [text]);
  return <>{nodes}</>;
});

function linkify(text: string, k: string) {
  return splitUrls(text).map((p, i) =>
    p.url ? (
      <a key={`${k}-${i}`} href={p.url} target="_blank" rel="noopener noreferrer" className="text-sky-400 underline decoration-sky-400/40 underline-offset-2 hover:text-sky-300">
        {p.text}
      </a>
    ) : (
      <span key={`${k}-${i}`}>{p.text}</span>
    ),
  );
}
