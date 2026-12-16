import { useCallback, useEffect, useRef, useState } from "react";
import {
  type Action,
  type Campaign,
  call,
  type Event,
  type NaiveResult,
  type Retro,
  type Step,
  type Tick,
  type World,
} from "./api";
import { Nav } from "./Landing";
import { LogLines } from "./Terminal";

type View = { campaign: Campaign; actions: Action[] | null; events: Event[] };

const tickEvery = 1000;

const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

export function Demo() {
  const [playbook, setPlaybook] = useState<"rotate" | "fix">("rotate");
  const [steps, setSteps] = useState<Step[]>([]);
  const [campaign, setCampaign] = useState<Campaign | null>(null);
  const [actions, setActions] = useState<Action[]>([]);
  const [events, setEvents] = useState<Event[]>([]);
  const [world, setWorld] = useState<World | null>(null);
  const [retro, setRetro] = useState<Retro | null>(null);
  const [naive, setNaive] = useState<NaiveResult | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [error, setError] = useState("");
  const fail = useCallback((e: unknown) => setError(message(e)), []);
  const [busy, setBusy] = useState(false);
  const since = useRef(0);
  const chaos = useRef({ kill: false, late: false });
  const start = campaign ? Date.parse(campaign.createdAt) : 0;
  const running = campaign?.status === "running";

  useEffect(() => {
    call<{ steps: Step[] }>("GET", `/api/playbooks/${playbook}`)
      .then((p) => setSteps(p.steps))
      .catch(fail);
  }, [playbook, fail]);

  useEffect(() => {
    call<{ world: World }>("GET", "/api/sandbox")
      .then((s) => setWorld(s.world))
      .catch(fail);
  }, [fail]);

  const refresh = useCallback(async (id: string) => {
    const v = await call<View>("GET", `/api/campaigns/${id}?since=${since.current}`);
    setCampaign(v.campaign);
    setActions(v.actions ?? []);
    if (v.events.length > 0) {
      const last = v.events[v.events.length - 1];
      if (last) since.current = Date.parse(last.at);
      setEvents((old) => [...old, ...v.events]);
    }
    const s = await call<{ world: World }>("GET", "/api/sandbox");
    setWorld(s.world);
    if (v.campaign.status !== "running") setRetro(await call<Retro>("GET", `/api/campaigns/${id}/retro`));
  }, []);

  // Each tick is one short-lived worker. The browser is the clock; the ledger is the truth.
  useEffect(() => {
    if (!campaign || !running) return;
    const id = campaign.id;
    let stop = false;
    const timer = setInterval(async () => {
      if (stop) return;
      try {
        await call<Tick>("POST", `/api/campaigns/${id}/tick`);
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

  const startLeak = async () => {
    setBusy(true);
    setError("");
    setEvents([]);
    setRetro(null);
    setNaive(null);
    setSelected(null);
    since.current = 0;
    chaos.current = { kill: false, late: false };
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

  const arm = async (kind: "kill_worker" | "rename_field" | "late_repo") => {
    if (!campaign) return;
    if (kind === "kill_worker") chaos.current.kill = true;
    if (kind === "late_repo") chaos.current.late = true;
    try {
      await call("POST", `/api/campaigns/${campaign.id}/chaos`, { kind });
    } catch (e) {
      fail(e);
    }
  };

  const runNaive = async () => {
    try {
      setNaive(
        await call<NaiveResult>("POST", "/api/naive", {
          kill: chaos.current.kill,
          lateRepo: chaos.current.late,
        }),
      );
    } catch (e) {
      fail(e);
    }
  };

  const stepState = (id: string) => {
    const acts = actions.filter((a) => a.stepId === id);
    if (acts.length === 0) return "";
    for (const s of ["failed", "unknown", "sent", "receipt", "intended"] as const) {
      if (acts.some((a) => a.state === s)) return s;
    }
    return "verified";
  };

  const picked = actions.find((a) => a.id === selected);
  const effects = (world?.effects ?? []).filter((e) => e.actionId === selected);

  return (
    <>
      <Nav />
      <main className="wrap" id="main">
        <div className="demo-head">
          <div>
            <h1>Break it yourself</h1>
            <p className="small">
              Your own simulated AWS account, repos and mailbox. Nothing real is touched, and it expires in 24
              hours.
            </p>
          </div>
          <div className="toolbar" role="toolbar" aria-label="Demo controls">
            <label className="small">
              Playbook{" "}
              <select
                value={playbook}
                disabled={running}
                onChange={(e) => setPlaybook(e.target.value as "rotate" | "fix")}
              >
                <option value="rotate">rotate a leaked key</option>
                <option value="fix">fix a broken build</option>
              </select>
            </label>
            <button type="button" className="btn" onClick={startLeak} disabled={busy || running}>
              {playbook === "rotate" ? "Start leak" : "Break the build"}
            </button>
            <button
              type="button"
              className="btn ghost"
              onClick={() => arm("kill_worker")}
              disabled={!running}
            >
              Kill worker
            </button>
            {playbook === "fix" ? (
              <button
                type="button"
                className="btn ghost"
                onClick={() => arm("rename_field")}
                disabled={!running}
              >
                Rename field
              </button>
            ) : (
              <button
                type="button"
                className="btn ghost"
                onClick={() => arm("late_repo")}
                disabled={!running}
              >
                Add late repo
              </button>
            )}
            <button type="button" className="btn ghost" onClick={runNaive} disabled={playbook !== "rotate"}>
              Run naive
            </button>
          </div>
        </div>
        {error && (
          <p className="error" role="alert">
            {error}
          </p>
        )}

        <div className="card" style={{ marginBottom: 16 }}>
          <h2>Playbook: {playbook}</h2>
          <div className="dag">
            {steps.map((s, i) => (
              <span key={s.id} style={{ display: "contents" }}>
                {i > 0 && (
                  <span className="arrow" aria-hidden="true">
                    →
                  </span>
                )}
                <span className={`node state-${stepState(s.id)}`} title={`${s.adapter}.${s.operation}`}>
                  {s.id}
                  {s.fanOut ? " ×n" : ""}
                </span>
              </span>
            ))}
          </div>
        </div>

        <div className="grid">
          <div className="card">
            <h2>
              Actions{" "}
              {campaign && (
                <span className="pill small">
                  {campaign.id} · {campaign.status}
                </span>
              )}
            </h2>
            <div className="scroll">
              <table>
                <thead>
                  <tr>
                    <th>action</th>
                    <th>step</th>
                    <th>state</th>
                    <th>tries</th>
                    <th>lease</th>
                  </tr>
                </thead>
                <tbody>
                  {actions.map((a) => (
                    <tr
                      key={a.id}
                      className="row"
                      aria-selected={a.id === selected}
                      tabIndex={0}
                      onClick={() => setSelected(a.id)}
                      onKeyDown={(e) => e.key === "Enter" && setSelected(a.id)}
                    >
                      <td>{a.id}</td>
                      <td>
                        {a.stepId}
                        {a.itemKey ? `[${a.itemKey}]` : ""}
                      </td>
                      <td className={`state-${a.state}`}>{a.state}</td>
                      <td>{a.attempts}</td>
                      <td>{a.leaseHolder ?? ""}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            {actions.length === 0 && <p className="small">Start a campaign to see its actions.</p>}
          </div>

          <div className="terminal">
            <header>
              <i />
              <i />
              <i />
              <span>events</span>
            </header>
            <ol aria-live="polite">
              <LogLines
                lines={events.map((e) => ({ at: Date.parse(e.at), worker: e.worker, text: e.text }))}
                start={start}
              />
            </ol>
          </div>
        </div>

        <div className="grid">
          <div className="card">
            <h2>Proof</h2>
            {picked ? (
              <>
                <p className="small">
                  {picked.adapter}.{picked.operation}: every move this action made, and every write in the
                  world that carries its ID. A write that landed twice would show twice.
                </p>
                <table>
                  <tbody>
                    {(picked.history ?? []).map((m) => (
                      <tr key={`${m.at}-${m.from}-${m.to}`}>
                        <td>
                          {m.from} → {m.to}
                        </td>
                        <td>{m.worker}</td>
                        <td>{m.reason}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
                <h3 className="small">Writes with this ID ({effects.length})</h3>
                <ul className="mono small">
                  {effects.map((e) => (
                    <li key={`${e.at}-${e.target}`}>
                      {e.op} {e.target}
                    </li>
                  ))}
                </ul>
              </>
            ) : (
              <p className="small">Pick an action to see its history and the writes it caused.</p>
            )}
          </div>

          <div className="card">
            <h2>World</h2>
            {world && (
              <ul className="mono small">
                {(world.users ?? []).map((u) => (
                  <li key={u.name}>
                    {u.name}: {u.keys.filter((k) => !k.deleted).length} active key(s),{" "}
                    {u.keys.filter((k) => k.deleted).length} revoked
                  </li>
                ))}
                <li>repos: {(world.repos ?? []).map((r) => r.name).join(", ")}</li>
                <li>CI result field: {world.ciField}</li>
                <li>mail sent: {world.mailbox?.length ?? 0}</li>
              </ul>
            )}
            {naive && (
              <>
                <h3>Naive script, same chaos</h3>
                <p className="small">
                  {naive.calls} calls, {naive.writes} writes, {naive.restarts} restart(s)
                </p>
                <ul className="small">
                  {!naive.problems?.length ? (
                    <li>No problems this time.</li>
                  ) : (
                    naive.problems.map((p) => (
                      <li key={p} className="error">
                        {p}
                      </li>
                    ))
                  )}
                </ul>
              </>
            )}
          </div>
        </div>

        {retro && (
          <div className="card" style={{ marginBottom: 48 }}>
            <h2>Retro</h2>
            {retro.source === "recorded" && <p className="label">recorded model response</p>}
            {retro.note && <p className="small">{retro.note}</p>}
            {retro.summary && <p>{retro.summary}</p>}
            <ul className="claims">
              {(retro.claims ?? []).map((c) => (
                <li key={c.text}>
                  <span className={`badge ${c.supported ? "ok" : "bad"}`}>
                    {c.supported ? "supported" : "unsupported"}
                  </span>
                  {c.text} <span className="mono small">{c.actions.join(" ")}</span>
                  {c.problem && <span className="small error"> ({c.problem})</span>}
                </li>
              ))}
            </ul>
            <h3 className="small">Ledger facts</h3>
            <div className="scroll">
              <table>
                <thead>
                  <tr>
                    <th>action</th>
                    <th>step</th>
                    <th>state</th>
                    <th>what happened</th>
                  </tr>
                </thead>
                <tbody>
                  {(retro.facts ?? []).map((f) => (
                    <tr key={f.action}>
                      <td>{f.action}</td>
                      <td>
                        {f.step}
                        {f.item ? `[${f.item}]` : ""}
                      </td>
                      <td className={`state-${f.state}`}>{f.state}</td>
                      <td style={{ whiteSpace: "normal" }}>
                        {[
                          f.recovered && "taken over after its worker died",
                          f.change && `adapted: ${JSON.stringify(f.change)}`,
                          (f.moves ?? []).join(" → "),
                        ]
                          .filter(Boolean)
                          .join(" · ")}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        )}
      </main>
    </>
  );
}
