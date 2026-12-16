import { useState } from "react";
import { outcome } from "./HeroDemo";
import { Nav } from "./Landing";
import { Frame, Icon, Log, Pipeline, Status, toLines } from "./parts";
import { type Playbook, useCampaign } from "./useCampaign";

const playbooks: { id: Playbook; label: string }[] = [
  { id: "rotate", label: "Rotate a leaked key" },
  { id: "fix", label: "Fix a broken build" },
];

export function Demo() {
  const [playbook, setPlaybook] = useState<Playbook>("rotate");
  const c = useCampaign(playbook);
  const [selected, setSelected] = useState<string | null>(null);
  const start = c.campaign ? Date.parse(c.campaign.createdAt) : 0;
  const picked = c.actions.find((a) => a.id === selected);
  const effects = (c.world?.effects ?? []).filter((e) => e.actionId === selected);
  const o = outcome(c.world);

  return (
    <>
      <Nav />
      <main id="main" className="wrap app">
        <div className="app-head">
          <div>
            <p className="kicker">Live demo</p>
            <h1>Break it yourself.</h1>
            <p className="lede">
              Your own sandboxed AWS account, repos and mailbox. Start a campaign, then break it while it
              runs.
            </p>
          </div>
        </div>

        <div className="toolbar" role="toolbar" aria-label="Demo controls">
          <fieldset className="segmented">
            <legend className="sr-only">Playbook</legend>
            {playbooks.map((p) => (
              <button
                key={p.id}
                type="button"
                aria-pressed={p.id === playbook}
                disabled={c.running}
                onClick={() => setPlaybook(p.id)}
              >
                {p.label}
              </button>
            ))}
          </fieldset>
          <button type="button" className="btn primary" onClick={c.start} disabled={c.busy || c.running}>
            <Icon name="play" /> {playbook === "rotate" ? "Start leak" : "Break the build"}
          </button>
          <span className="divider" aria-hidden="true" />
          <span className="muted small">Chaos</span>
          <button
            type="button"
            className="btn danger"
            onClick={() => c.arm("kill_worker")}
            disabled={!c.running || c.armed.includes("kill_worker")}
          >
            <Icon name="kill" /> Kill worker
          </button>
          {playbook === "rotate" ? (
            <button
              type="button"
              className="btn"
              onClick={() => c.arm("late_repo")}
              disabled={!c.running || c.armed.includes("late_repo")}
            >
              <Icon name="plus" /> Add late repo
            </button>
          ) : (
            <button
              type="button"
              className="btn"
              onClick={() => c.arm("rename_field")}
              disabled={!c.running || c.armed.includes("rename_field")}
            >
              <Icon name="swap" /> Rename field
            </button>
          )}
          <span className="spacer" />
          <Status status={c.campaign?.status} id={c.campaign?.id} />
        </div>
        {c.error && (
          <p className="error" role="alert">
            {c.error}
          </p>
        )}

        <Frame title={`playbook · ${playbook}`} className="mb">
          <div className="pipeline-wrap">
            <Pipeline steps={c.steps} actions={c.actions} done={!!c.campaign && !c.running} />
          </div>
        </Frame>

        <div className="grid-2 mb">
          <Frame title="Ledger" right={<span className="muted mono">{c.actions.length} actions</span>}>
            <div className="scroll">
              <table className="table">
                <thead>
                  <tr>
                    <th>action</th>
                    <th>step</th>
                    <th>state</th>
                    <th>tries</th>
                    <th>worker</th>
                  </tr>
                </thead>
                <tbody>
                  {c.actions.map((a) => (
                    <tr
                      key={a.id}
                      className="row"
                      aria-selected={a.id === selected}
                      tabIndex={0}
                      onClick={() => setSelected(a.id)}
                      onKeyDown={(e) => e.key === "Enter" && setSelected(a.id)}
                    >
                      <td className="mono">{a.id}</td>
                      <td>
                        {a.stepId}
                        {a.itemKey ? <span className="muted">[{a.itemKey}]</span> : null}
                      </td>
                      <td>
                        <span className={`state s-${a.state}`}>{a.state}</span>
                      </td>
                      <td className="mono">{a.attempts}</td>
                      <td className="mono muted">{a.leaseHolder ?? ""}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
              {c.actions.length === 0 && <p className="empty">Start a campaign to fill the ledger.</p>}
            </div>
          </Frame>
          <Frame title="Events" right={<span className="muted mono">one worker per second</span>}>
            <Log lines={toLines(c.events)} start={start} empty="Events from each worker appear here." />
          </Frame>
        </div>

        <div className="grid-3 mb">
          <Frame title="World">
            <dl className="kv">
              <div>
                <dt>active keys</dt>
                <dd>{o.active}</dd>
              </div>
              <div>
                <dt>revoked keys</dt>
                <dd>{o.revoked}</dd>
              </div>
              <div>
                <dt>repos</dt>
                <dd>{(c.world?.repos ?? []).map((r) => r.name).join(", ") || "—"}</dd>
              </div>
              <div>
                <dt>CI result field</dt>
                <dd>{c.world?.ciField ?? "—"}</dd>
              </div>
              <div>
                <dt>mail sent</dt>
                <dd>{o.mail}</dd>
              </div>
              <div>
                <dt>duplicate writes</dt>
                <dd className={o.duplicates === 0 ? "good" : "bad"}>{o.duplicates}</dd>
              </div>
            </dl>
          </Frame>

          <Frame title="Proof">
            {picked ? (
              <div className="proof">
                <p className="muted small">
                  <span className="mono">
                    {picked.adapter}.{picked.operation}
                  </span>{" "}
                  — every move, and every write in the world stamped with its ID.
                </p>
                <ol className="moves">
                  {(picked.history ?? []).map((m) => (
                    <li key={`${m.at}-${m.from}-${m.to}`}>
                      <span className="mono">
                        {m.from} → {m.to}
                      </span>
                      <span className="muted">{m.reason}</span>
                    </li>
                  ))}
                </ol>
                <p className="small">
                  <b>Writes with this ID ({effects.length})</b>
                </p>
                <ul className="mono small">
                  {effects.map((e) => (
                    <li key={`${e.at}-${e.target}`}>
                      {e.op} {e.target}
                    </li>
                  ))}
                </ul>
              </div>
            ) : (
              <p className="empty">
                Pick an action in the ledger to see its history and the writes it caused.
              </p>
            )}
          </Frame>

          <Frame title="Naive script, same chaos">
            {c.naive ? (
              <div className="naive">
                <p className="muted small mono">
                  {c.naive.calls} calls · {c.naive.writes} writes · {c.naive.restarts} restart(s)
                </p>
                {c.naive.problems?.length ? (
                  <ul>
                    {c.naive.problems.map((p) => (
                      <li key={p} className="bad">
                        <Icon name="cross" /> {p}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p className="good">No problems this time.</p>
                )}
              </div>
            ) : (
              <p className="empty">A plain retrying script, run with the chaos you armed.</p>
            )}
            <div className="frame-foot">
              <button type="button" className="btn" onClick={c.runNaive} disabled={playbook !== "rotate"}>
                Run naive
              </button>
            </div>
          </Frame>
        </div>

        {c.retro && (
          <Frame
            title="Retro"
            right={
              c.retro.source === "recorded" ? (
                <span className="badge warn">recorded model response</span>
              ) : null
            }
            className="mb retro"
          >
            <div className="retro-body">
              {c.retro.note && <p className="muted">{c.retro.note}</p>}
              {c.retro.summary && <p className="summary">{c.retro.summary}</p>}
              <ul className="claims">
                {(c.retro.claims ?? []).map((cl) => (
                  <li key={cl.text}>
                    <span className={`badge ${cl.supported ? "ok" : "bad"}`}>
                      <Icon name={cl.supported ? "check" : "cross"} size={12} />
                      {cl.supported ? "supported" : "unsupported"}
                    </span>
                    <span>
                      {cl.text} <span className="mono muted small">{cl.actions.join(" ")}</span>
                      {cl.problem && <span className="bad small"> ({cl.problem})</span>}
                    </span>
                  </li>
                ))}
              </ul>
              <details className="facts">
                <summary>Ledger facts the model was given</summary>
                <table className="table">
                  <tbody>
                    {(c.retro.facts ?? []).map((f) => (
                      <tr key={f.action}>
                        <td className="mono">{f.action}</td>
                        <td>
                          {f.step}
                          {f.item ? `[${f.item}]` : ""}
                        </td>
                        <td>
                          <span className={`state s-${f.state}`}>{f.state}</span>
                        </td>
                        <td className="wrapcell muted">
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
              </details>
            </div>
          </Frame>
        )}
      </main>
    </>
  );
}
