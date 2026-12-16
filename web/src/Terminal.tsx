import { useEffect, useRef, useState } from "react";

export type Line = { at: number; worker: string; text: string };

export function tone(text: string): string {
  if (text.includes("exited 137") || text.includes("→ failed")) return "bad";
  if (text.includes("→ unknown") || text.startsWith("chaos")) return "warn";
  if (text.includes("→ verified") || text.includes("skip execute")) return "ok";
  return "";
}

function stamp(ms: number): string {
  return `+${(ms / 1000).toFixed(1)}s`;
}

// LogLines renders event lines with a time offset, worker and colored text.
export function LogLines({ lines, start }: { lines: Line[]; start: number }) {
  return (
    <>
      {lines.map((l, i) => (
        // Lines are append-only, so the index is a stable key.
        // biome-ignore lint/suspicious/noArrayIndexKey: append-only list
        <li key={i}>
          <span className="t">{stamp(l.at - start)}</span> <span className="w">{l.worker}</span>{" "}
          <span className={tone(l.text)}>{l.text}</span>
        </li>
      ))}
    </>
  );
}

// Replay plays a recorded trace line by line while it is on screen, then loops.
export function Replay({ title, lines }: { title: string; lines: Line[] }) {
  const [shown, setShown] = useState(0);
  const box = useRef<HTMLOListElement>(null);
  const visible = useRef(false);

  useEffect(() => {
    const el = box.current;
    if (!el) return;
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) {
      setShown(lines.length);
      return;
    }
    const io = new IntersectionObserver(([e]) => {
      visible.current = e?.isIntersecting ?? false;
    });
    io.observe(el);
    const timer = setInterval(() => {
      if (visible.current) setShown((n) => (n >= lines.length + 4 ? 0 : n + 1));
    }, 650);
    return () => {
      clearInterval(timer);
      io.disconnect();
    };
  }, [lines.length]);

  useEffect(() => {
    if (shown > 0) box.current?.scrollTo({ top: box.current.scrollHeight });
  }, [shown]);

  return (
    <figure className="terminal" aria-label={title}>
      <header>
        <i />
        <i />
        <i />
        <span>{title}</span>
      </header>
      <ol ref={box} aria-live="off">
        <LogLines lines={lines.slice(0, shown)} start={0} />
      </ol>
    </figure>
  );
}
