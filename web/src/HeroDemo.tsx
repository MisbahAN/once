import type { World } from "./api";
import { Frame, Icon, Log, Pipeline, Status, toLines } from "./parts";
import { useCampaign } from "./useCampaign";

// outcome reads the world after a run: what a person would check by hand.
export function outcome(world: World | null) {
  const keys = (world?.users ?? []).flatMap((u) => u.keys);
  const byAction = new Map<string, number>();
  for (const e of world?.effects ?? []) byAction.set(e.actionId, (byAction.get(e.actionId) ?? 0) + 1);
  let duplicates = 0;
  for (const n of byAction.values()) duplicates += n - 1;
  return {
    active: keys.filter((k) => !k.deleted).length,
    revoked: keys.filter((k) => k.deleted).length,
    mail: world?.mailbox?.length ?? 0,
    duplicates,
  };
}

// HeroDemo is the real thing, small: a live rotation in the visitor's own sandbox.
export function HeroDemo() {
  const c = useCampaign("rotate");
  const done = c.campaign && !c.running;
  const o = outcome(c.world);
  const start = c.campaign ? Date.parse(c.campaign.createdAt) : 0;

  return (
    <Frame
      className="hero-frame"
      title={<>rotate · leaked AWS key</>}
      right={<Status status={c.campaign?.status} id={c.campaign?.id} />}
    >
      <div className="hero-controls">
        <div className="controls">
          <button type="button" className="btn primary" onClick={c.start} disabled={c.busy || c.running}>
            <Icon name="play" /> {done ? "Run it again" : "Start the leak"}
          </button>
          <button
            type="button"
            className="btn danger"
            onClick={() => c.arm("kill_worker")}
            disabled={!c.running || c.armed.includes("kill_worker")}
          >
            <Icon name="kill" /> Kill worker
          </button>
          <button
            type="button"
            className="btn"
            onClick={() => c.arm("late_repo")}
            disabled={!c.running || c.armed.includes("late_repo")}
          >
            <Icon name="plus" /> Add late repo
          </button>
        </div>
        {done ? (
          <ul className="outcome" aria-label="Outcome">
            <li>
              <b>{o.active}</b> active key
            </li>
            <li>
              <b>{o.revoked}</b> revoked
            </li>
            <li>
              <b>{o.mail}</b> email
            </li>
            <li className={o.duplicates === 0 ? "good" : "bad"}>
              <b>{o.duplicates}</b> duplicate writes
            </li>
          </ul>
        ) : (
          <a className="link" href="/demo">
            Full demo, with the ledger and proof <Icon name="arrow" />
          </a>
        )}
      </div>
      <div className="hero-demo">
        <div className="hero-steps">
          <div className="label">Playbook</div>
          <Pipeline steps={c.steps} actions={c.actions} done={!!done} compact />
        </div>
        <div className="hero-log">
          <div className="label">Ledger events</div>
          <Log
            lines={toLines(c.events)}
            start={start}
            empty={
              <>
                Press <b>Start the leak</b>, then hit <b>Kill worker</b> while it's writing. Another worker
                takes over without repeating a single write.
              </>
            }
          />
        </div>
      </div>
      {c.error && (
        <p className="frame-error" role="alert">
          {c.error}
        </p>
      )}
    </Frame>
  );
}
