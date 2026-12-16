import { AsciiField } from "./AsciiField";
import stats from "./data/stats.json";
import traces from "./data/traces.json";
import { type Line, Replay } from "./Terminal";

const story = (name: string): Line[] => traces.find((t) => t.name === name)?.lines ?? [];

const machine = `intended ──▶ sent ──▶ receipt ──▶ verified
               │         │          │
               │         │          └──▶ unknown ──▶ verified
               ▼         ▼                  │
             failed    failed               └──▶ failed`;

export function Nav() {
  return (
    <nav className="top wrap" aria-label="Main">
      <a className="brand" href="/">
        once
      </a>
      <ul>
        <li>
          <a href="/#how">How it works</a>
        </li>
        <li>
          <a href="/#numbers">Numbers</a>
        </li>
        <li>
          <a href="/demo">Demo</a>
        </li>
      </ul>
    </nav>
  );
}

export function Landing() {
  return (
    <>
      <a className="skip" href="#main">
        Skip to content
      </a>
      <header className="hero">
        <AsciiField />
        <Nav />
        <div className="wrap">
          <h1>Finishes the job exactly once, even if it crashes halfway.</h1>
          <p>
            once is a recovery agent. When an AWS key leaks or CI breaks, it runs the fix as a playbook of
            small steps. Every step is written to a ledger before it touches the world and checked
            independently after, so a worker that dies mid-step never repeats a write or leaves the job half
            done.
          </p>
          <div className="cta">
            <a className="btn" href="/demo">
              Break it yourself
            </a>
            <a className="btn ghost" href="#how">
              How it works
            </a>
          </div>
        </div>
      </header>

      <main id="main" className="wrap">
        <section className="feature" id="how">
          <div>
            <div className="eyebrow">Crash recovery</div>
            <h2>Kill the worker. Nothing happens twice.</h2>
            <p>
              Each write carries its action ID. When a worker dies after the write landed but before it saved
              the receipt, the next worker waits out the lease, asks the outside world whether that ID already
              landed, and skips the write. A repo that starts using the key mid-run is caught by a second
              search right before the old key is revoked.
            </p>
            <p className="small">
              Recorded from the real engine: key rotation, worker killed, late repo added.
            </p>
          </div>
          <Replay title="rotate · kill worker · late repo" lines={story("crash")} />
        </section>

        <section className="feature">
          <div>
            <div className="eyebrow">The ledger</div>
            <h2>Verified means checked, not returned 200.</h2>
            <p>
              Only one function may change an action's state, and a test fails the build if anything else
              tries. An action becomes verified only when an independent check sees the effect: a revoked key
              must be gone from the list and rejected by auth. If the check can't tell yet, the action waits
              as unknown.
            </p>
          </div>
          <figure style={{ margin: 0 }}>
            <pre className="machine">{machine}</pre>
            <figcaption className="small">
              Every action moves through these states, and only forward.
            </figcaption>
          </figure>
        </section>

        <section className="feature">
          <div>
            <div className="eyebrow">Model proposes, code decides</div>
            <h2>When CI renames a field, the model maps it. Verify still decides.</h2>
            <p>
              The fix playbook recalls a past fix, but only one that was verified to work. If CI starts
              reporting its result under a new name, Claude proposes the mapping, code checks the field
              exists, and the CI check runs again. The retro's claims must cite action IDs, and code marks
              each one supported or not.
            </p>
            <p className="small">The site replays recorded model responses, so a visit never spends money.</p>
          </div>
          <Replay title="fix · CI field renamed" lines={story("adapt")} />
        </section>

        <section className="numbers" id="numbers" aria-labelledby="numbers-h">
          <h2 id="numbers-h">Numbers</h2>
          <p className="small">
            Deterministic simulation: real playbooks, simulated world, random crashes, retries and late repos.
            Every seed replays exactly.
          </p>
          <dl>
            {stats.items.map((s) => (
              <div className="stat" key={s.label}>
                <dt>{s.label}</dt>
                <dd>{s.value}</dd>
              </div>
            ))}
          </dl>
          <p className="small">Measured on {stats.setup}.</p>
        </section>
      </main>
      <footer>
        <div className="wrap">once · a recovery agent that finishes the job exactly once</div>
      </footer>
    </>
  );
}
