import { useCallback, useEffect, useRef, useState } from "react";
import {
  type Action,
  type Campaign,
  call,
  type Event,
  type NaiveResult,
  type Retro,
  type Step,
  type World,
} from "./api";

export type Playbook = "rotate" | "fix";
export type Chaos = "kill_worker" | "late_repo" | "rename_field";

type View = { campaign: Campaign; actions: Action[] | null; events: Event[] };

const tickEvery = 1000;

const key = (e: Event) => `${e.at}|${e.worker}|${e.text}`;

const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

// useCampaign drives one visitor campaign: the browser is the clock, the ledger is the truth.
export function useCampaign(playbook: Playbook) {
  const [steps, setSteps] = useState<Step[]>([]);
  const [campaign, setCampaign] = useState<Campaign | null>(null);
  const [actions, setActions] = useState<Action[]>([]);
  const [events, setEvents] = useState<Event[]>([]);
  const [world, setWorld] = useState<World | null>(null);
  const [retro, setRetro] = useState<Retro | null>(null);
  const [naive, setNaive] = useState<NaiveResult | null>(null);
  const [armed, setArmed] = useState<Chaos[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const since = useRef(0);
  const fail = useCallback((e: unknown) => setError(message(e)), []);
  const running = campaign?.status === "running";

  useEffect(() => {
    call<{ steps: Step[] }>("GET", `/api/playbooks/${playbook}`)
      .then((p) => setSteps(p.steps))
      .catch(fail);
  }, [playbook, fail]);

  const refresh = useCallback(async (id: string) => {
    const v = await call<View>("GET", `/api/campaigns/${id}?since=${since.current}`);
    setCampaign(v.campaign);
    setActions(v.actions ?? []);
    const last = v.events[v.events.length - 1];
    if (last) {
      since.current = Date.parse(last.at);
      // Overlapping polls can return the same event twice; keep one.
      setEvents((old) => {
        const seen = new Set(old.map(key));
        return [...old, ...v.events.filter((e) => !seen.has(key(e)))];
      });
    }
    const s = await call<{ world: World }>("GET", "/api/sandbox");
    setWorld(s.world);
    if (v.campaign.status !== "running") setRetro(await call<Retro>("GET", `/api/campaigns/${id}/retro`));
  }, []);

  useEffect(() => {
    if (!campaign || !running) return;
    const id = campaign.id;
    let stop = false;
    const timer = setInterval(async () => {
      if (stop) return;
      try {
        await call("POST", `/api/campaigns/${id}/tick`);
        await refresh(id);
      } catch (e) {
        fail(e);
      }
    }, tickEvery);
    return () => {
      stop = true;
      clearInterval(timer);
    };
  }, [campaign, running, refresh, fail]);

  const start = async () => {
    setBusy(true);
    setError("");
    setEvents([]);
    setActions([]);
    setRetro(null);
    setNaive(null);
    setArmed([]);
    since.current = 0;
    try {
      await call("POST", "/api/sandbox/reset");
      const { id } = await call<{ id: string }>("POST", "/api/campaigns", { playbook });
      await refresh(id);
    } catch (e) {
      fail(e);
    } finally {
      setBusy(false);
    }
  };

  const arm = async (kind: Chaos) => {
    if (!campaign) return;
    try {
      await call("POST", `/api/campaigns/${campaign.id}/chaos`, { kind });
      setArmed((a) => [...a, kind]);
    } catch (e) {
      fail(e);
    }
  };

  const runNaive = async () => {
    try {
      setNaive(
        await call<NaiveResult>("POST", "/api/naive", {
          kill: armed.includes("kill_worker"),
          lateRepo: armed.includes("late_repo"),
        }),
      );
    } catch (e) {
      fail(e);
    }
  };

  return {
    steps,
    campaign,
    actions,
    events,
    world,
    retro,
    naive,
    armed,
    error,
    busy,
    running,
    start,
    arm,
    runNaive,
  };
}

export type CampaignState = ReturnType<typeof useCampaign>;

// stepState folds a step's actions into one state, worst first.
export function stepState(actions: Action[], id: string): string {
  const acts = actions.filter((a) => a.stepId === id);
  if (acts.length === 0) return "idle";
  for (const s of ["failed", "unknown", "sent", "receipt", "intended"] as const) {
    if (acts.some((a) => a.state === s)) return s;
  }
  return "verified";
}
