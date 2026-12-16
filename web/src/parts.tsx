import { type ReactNode, useEffect, useRef } from "react";
import type { Action, Event, Step } from "./api";
import { stepState } from "./useCampaign";

const paths = {
  play: "M5 3.5v9l7.5-4.5z",
  kill: "M8 1.5 9.6 6l4.4.2-3.5 2.8 1.2 4.5L8 11l-3.7 2.5 1.2-4.5L2 6.2 6.4 6z",
  plus: "M8 3v10M3 8h10",
  swap: "M3 5.5h9l-2.5-2.5M13 10.5H4l2.5 2.5",
  check: "M3.5 8.5 6.5 11.5 12.5 4.5",
  cross: "M4 4l8 8M12 4l-8 8",
  arrow: "M3 8h10M9 4l4 4-4 4",
} as const;

export function Icon({ name, size = 14 }: { name: keyof typeof paths; size?: number }) {
  const filled = name === "play" || name === "kill";
  return (
    <svg width={size} height={size} viewBox="0 0 16 16" aria-hidden="true" className="icon">
      <path
        d={paths[name]}
        fill={filled ? "currentColor" : "none"}
        stroke={filled ? "none" : "currentColor"}
        strokeWidth="1.6"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

// Frame is a window: the hairline chrome every product shot on the site sits in.
export function Frame({
  title,
  right,
  children,
  className = "",
}: {
  title: ReactNode;
  right?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section className={`frame ${className}`}>
      <header className="frame-bar">
        <span className="dots" aria-hidden="true">
          <i />
          <i />
          <i />
        </span>
        {typeof title === "string" ? (
          <h2 className="frame-title">{title}</h2>
        ) : (
          <span className="frame-title">{title}</span>
        )}
        <span className="frame-right">{right}</span>
      </header>
      {children}
    </section>
  );
}

export function tone(text: string): string {
  if (text.includes("exited 137") || text.includes("→ failed")) return "bad";
  if (text.includes("→ unknown") || text.startsWith("chaos") || text.includes("proposed")) return "warn";
  if (text.includes("→ verified") || text.includes("skip execute")) return "ok";
  return "";
}

export type Line = { at: number; worker: string; text: string };

export function toLines(events: Event[]): Line[] {
  return events.map((e) => ({ at: Date.parse(e.at), worker: e.worker, text: e.text }));
}

// Log is the event stream, newest at the bottom, pinned to the end as it grows.
export function Log({ lines, start, empty }: { lines: Line[]; start: number; empty?: ReactNode }) {
  const box = useRef<HTMLOListElement>(null);
  useEffect(() => {
    if (lines.length > 0) box.current?.scrollTo({ top: box.current.scrollHeight, behavior: "smooth" });
  }, [lines.length]);
  return (
    <ol className="log" ref={box} aria-live="polite">
      {lines.length === 0 && empty && <li className="log-empty">{empty}</li>}
      {lines.map((l, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: append-only list
        <li key={i} className={`log-line ${tone(l.text)}`}>
          <span className="log-t">{`${((l.at - start) / 1000).toFixed(1)}s`}</span>
          <span className="log-w">{l.worker}</span>
          <span className="log-x">{l.text}</span>
        </li>
      ))}
    </ol>
  );
}

const stateLabel: Record<string, string> = {
  idle: "waiting",
  intended: "planned",
  sent: "in flight",
  receipt: "acknowledged",
  unknown: "checking",
  verified: "verified",
  failed: "failed",
};

// Pipeline draws the playbook as connected nodes; fan-out steps list their items.
export function Pipeline({
  steps,
  actions,
  compact,
  done,
}: {
  steps: Step[];
  actions: Action[];
  compact?: boolean;
  done?: boolean;
}) {
  return (
    <ol className={`pipeline ${compact ? "compact" : ""}`}>
      {steps.map((s) => {
        const state = stepState(actions, s.id);
        const items = actions.filter((a) => a.stepId === s.id && a.itemKey);
        return (
          <li key={s.id} className={`node s-${state}`}>
            <span className="node-dot" aria-hidden="true" />
            <span className="node-name">{s.id.replace("_", " ")}</span>
            {!compact && (
              <span className="node-op">
                {s.adapter}.{s.operation}
              </span>
            )}
            <span className="node-state">
              {state === "idle" && done ? "nothing to do" : stateLabel[state]}
            </span>
            {s.fanOut && items.length > 0 && (
              <span className="node-items">
                {items.map((a) => (
                  <span key={a.id} className={`chip s-${a.state}`}>
                    {a.itemKey}
                  </span>
                ))}
              </span>
            )}
          </li>
        );
      })}
    </ol>
  );
}

export function Status({ status, id }: { status?: string; id?: string }) {
  const s = status ?? "idle";
  return (
    <span className={`status st-${s}`}>
      <span className="status-dot" aria-hidden="true" />
      {s === "idle" ? "idle" : `${id} · ${s}`}
    </span>
  );
}
