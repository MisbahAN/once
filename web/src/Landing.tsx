import { useEffect, useState } from "react";
import stats from "./data/stats.json";
import traces from "./data/traces.json";
import { HeroDemo } from "./HeroDemo";
import { Frame, Icon, type Line, Log } from "./parts";

export function Nav() {
  return (
    <header className="nav">
      <div className="wrap nav-in">
        <a className="brand" href="/" aria-label="once home">
          <span className="mark" aria-hidden="true" />
          once
        </a>
        <nav aria-label="Main">
          <a href="/#how">How it works</a>
          <a href="/#numbers">Numbers</a>
          <a className="btn small primary" href="/demo">
            Open the demo
          </a>
        </nav>
      </div>
    </header>
  );
}

const story = (name: string): Line[] => traces.find((t) => t.name === name)?.lines ?? [];

// Replay plays a recorded trace line by line while on screen, then loops.
function Replay({ lines }: { lines: Line[] }) {
  const [shown, setShown] = useState(0);
  useEffect(() => {
    setShown(0);
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) {
      setShown(lines.length);
      return;
    }
    const t = setInterval(() => setShown((n) => (n >= lines.length + 5 ? 0 : n + 1)), 600);
    return () => clearInterval(t);
  }, [lines]);
  return <Log lines={lines.slice(0, shown)} start={0} />;
}

const tabs = [
  {
    id: "crash",
    label: "Kill the worker",
    note: "Rotation with the worker killed mid-write and a repo added late.",
  },
  {
    id: "adapt",
    label: "Rename the CI field",
    note: "A broken build fixed while CI renames its result field.",
  },
] as const;

function Recorded() {
  const [tab, setTab] = useState<(typeof tabs)[number]["id"]>("crash");
  const current = tabs.find((t) => t.id === tab) ?? tabs[0];
  return (
    <Frame
      title={
        <span className="tabs" role="tablist" aria-label="Recorded runs">
          {tabs.map((t) => (
            <button
              key={t.id}
              type="button"
              role="tab"
              aria-selected={t.id === tab}
              className={t.id === tab ? "tab on" : "tab"}
              onClick={() => setTab(t.id)}
            >
              {t.label}
            </button>
          ))}
        </span>
      }
      right={<span className="muted mono">recorded from the engine</span>}
    >
      <div className="recorded" role="tabpanel" aria-label={current.label}>
        <Replay lines={story(tab)} />
      </div>
      <p className="frame-note">{current.note}</p>
    </Frame>
  );
}

const machine = ["intended", "sent", "receipt", "verified"];

const features = [
  {
    title: "Write it down first",
    body: "Every step is an action in a MongoDB ledger before it touches anything. One function may change its state, and the build fails if anything else tries.",
    art: (
      <div className="art-states">
        {machine.map((s, i) => (
          <span key={s} className="pill" style={{ animationDelay: `${i * 0.6}s` }}>
            {s}
          </span>
        ))}
      </div>
    ),
  },
  {
    title: "Look before you retry",
    body: "Each write carries its action ID. A worker that takes over asks the world whether that ID already landed, and skips the write if it did.",
    art: (
      <pre className="art-code">
        <span className="c">{"// worker-824, after worker-947 died"}</span>
        {"\n"}lookup(<span className="a">act_b409bff51bb4</span>){"\n"}
        <span className="ok">→ landed, skip execute</span>
      </pre>
    ),
  },
  {
    title: "Verified means checked",
    body: "A 200 is not proof. A revoked key counts only when it's gone from the list and auth with it fails. Until then it waits as unknown.",
    art: (
      <ul className="art-checks">
        <li>
          <Icon name="check" /> key unlisted
        </li>
        <li>
          <Icon name="check" /> auth rejected
        </li>
        <li className="dim">
          <Icon name="check" /> verified
        </li>
      </ul>
    ),
  },
  {
    title: "The model proposes. Code decides.",
    body: "When CI renames a field, Claude maps it and code re-checks. The retro's claims must cite actions, and code marks each one supported or not.",
    art: (
      <div className="art-claim">
        <span className="badge ok">
          <Icon name="check" size={12} /> supported
        </span>
        <span>create_key recovered by lookup, so no second key was made.</span>
        <span className="mono muted">act_b409bff51bb4</span>
      </div>
    ),
  },
];

export function Landing() {
  return (
    <>
      <a className="skip" href="#main">
        Skip to content
      </a>
      <Nav />
      <main id="main">
        <section className="hero">
          <div className="glow" aria-hidden="true" />
          <div className="wrap hero-in">
            <p className="eyebrow">
              <span className="eyebrow-dot" /> Exactly-once recovery for leaked keys and broken builds
            </p>
            <h1>
              Kill it halfway.
              <br />
              It still finishes <em>exactly once.</em>
            </h1>
            <p className="lede">
              once rotates a leaked AWS key across every repo that uses it, as a ledger of small, checked
              steps. Crash the worker mid-write below. Another one picks up, and nothing happens twice.
            </p>
          </div>
          <div className="wrap wide">
            <HeroDemo />
          </div>
          <p className="stack mono">
            Go · Vector Search · Idempotency &amp; Exactly-Once Semantics · Distributed Tracing · MongoDB
            Atlas · Vercel
          </p>
        </section>

        <section className="wrap section" id="how">
          <div className="section-head">
            <p className="kicker">The problem</p>
            <h2>
              A script that dies halfway leaves a mess.
              <br />A script that retries makes a second key.
            </h2>
          </div>
          <div className="versus">
            <Frame title="retry.sh" right={<span className="badge bad">2 active keys</span>}>
              <ol className="steps-list">
                <li>creates the new key</li>
                <li className="bad">
                  <Icon name="cross" /> killed before saving that it did
                </li>
                <li>restarts from the top</li>
                <li className="bad">
                  <Icon name="cross" /> creates another key
                </li>
              </ol>
            </Frame>
            <Frame title="once" right={<span className="badge ok">1 key · 0 duplicates</span>}>
              <ol className="steps-list">
                <li>records the action, then creates the key</li>
                <li className="bad">
                  <Icon name="cross" /> killed before the receipt
                </li>
                <li>new worker takes the lease after 3 s</li>
                <li className="ok">
                  <Icon name="check" /> lookup finds the key, skips the write
                </li>
              </ol>
            </Frame>
          </div>
          <p className="caption">Same chaos, both measured in the demo. Try it yourself with "Run naive".</p>
        </section>

        <section className="wrap section">
          <div className="section-head">
            <p className="kicker">How it works</p>
            <h2>Four rules, each enforced by code.</h2>
          </div>
          <div className="bento">
            {features.map((f) => (
              <article key={f.title} className="card">
                <div className="card-art">{f.art}</div>
                <h3>{f.title}</h3>
                <p>{f.body}</p>
              </article>
            ))}
          </div>
        </section>

        <section className="wrap section" id="numbers" aria-labelledby="numbers-h">
          <div className="section-head">
            <p className="kicker">Numbers</p>
            <h2 id="numbers-h">Crashed tens of thousands of times. Never wrote twice.</h2>
          </div>
          <dl className="numbers">
            {stats.items.map((s) => (
              <div key={s.label}>
                <dd>{s.value}</dd>
                <dt>{s.label}</dt>
              </div>
            ))}
          </dl>
          <p className="caption mono">{stats.setup}</p>
        </section>

        <section className="wrap section">
          <div className="section-head">
            <p className="kicker">Recorded runs</p>
            <h2>Every line is from the real engine.</h2>
          </div>
          <Recorded />
        </section>

        <section className="wrap section cta">
          <h2>
            Break it <em>yourself.</em>
          </h2>
          <p className="lede">Your own sandboxed AWS account, repos and mailbox. Nothing real is touched.</p>
          <a className="btn primary large" href="/demo">
            Open the full demo <Icon name="arrow" />
          </a>
        </section>
      </main>
      <footer className="footer">
        <div className="wrap footer-in">
          <span className="brand small">
            <span className="mark" aria-hidden="true" />
            once
          </span>
          <span className="muted">Recovery agent that finishes the job exactly once.</span>
        </div>
      </footer>
    </>
  );
}
