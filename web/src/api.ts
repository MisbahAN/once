export type State = "intended" | "sent" | "receipt" | "verified" | "unknown" | "failed";

export type Move = { from: State; to: State; at: string; worker?: string; reason?: string };

export type Action = {
  id: string;
  stepId: string;
  itemKey?: string;
  adapter: string;
  operation: string;
  state: State;
  attempts: number;
  leaseHolder?: string;
  history: Move[] | null;
  adaptation?: Record<string, unknown>;
};

export type Event = { at: string; worker: string; text: string };

export type Campaign = {
  id: string;
  playbook: string;
  status: "running" | "done" | "halted";
  createdAt: string;
};

export type Effect = { actionId: string; op: string; target: string; at: string };

export type World = {
  users: { name: string; keys: { id: string; deleted: boolean }[] }[] | null;
  repos: { name: string; secrets: { name: string; value: string }[] | null }[] | null;
  mailbox: { id: string; subject: string }[] | null;
  ciField: string;
  effects: Effect[] | null;
};

export type Step = {
  id: string;
  adapter: string;
  operation: string;
  dependsOn: string[] | null;
  fanOut: boolean;
};

export type Tick = {
  worker: string;
  exited: number;
  crash?: string;
  driven: number;
  status: Campaign["status"];
};

export type Claim = { text: string; kind: string; actions: string[]; supported: boolean; problem?: string };

export type Fact = {
  action: string;
  step: string;
  item?: string;
  state: State;
  attempts: number;
  recovered: boolean;
  adapted: boolean;
  moves: string[] | null;
  change?: Record<string, unknown>;
};

export type Retro = {
  facts: Fact[] | null;
  summary?: string;
  claims: Claim[] | null;
  source?: string;
  note?: string;
};

export type NaiveResult = {
  calls: number;
  writes: number;
  restarts: number;
  error?: string;
  problems: string[];
};

export async function call<T>(method: "GET" | "POST", path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: "same-origin",
  });
  const data: unknown = await res.json().catch(() => null);
  if (!res.ok || data === null) {
    throw new Error((data as { error?: string } | null)?.error ?? `request failed (${res.status})`);
  }
  return data as T;
}
