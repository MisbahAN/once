# once

A recovery agent that finishes the job exactly once, even if it crashes halfway.

When an AWS key leaks, the fix has many steps. You find every repo that uses the key, create a new key, update each repo's secret, check that no repo started using the old key in the meantime, revoke it and tell the owner. A script that dies halfway leaves a mess, and a script that retries blindly makes a second key or sends a second email. once runs each step as an action in a MongoDB ledger. It writes the action down before touching the world and checks the result independently afterwards. A worker killed at any point is replaced, and the replacement finishes the job without repeating a write.

**Live demo:** [exactlyonce.vercel.app](https://exactlyonce.vercel.app). Start a leak, kill the worker mid-write, add a repo late and watch it recover. Then run the naive script with the same chaos and compare.

![The demo after a killed worker and a late repo](docs/img/demo.png)

## How it works

![Architecture: the browser ticks a Go API on Vercel; each tick runs one worker that drives one action through adapters; MongoDB Atlas holds the ledger, the sandboxed world and a vector-search recall index; Claude proposes and code verifies.](docs/img/architecture.svg)

- **Ledger.** Each action moves `intended → sent → receipt → verified`, with `unknown` and `failed` on the side. Only `ledger.Transition` writes state, through a fenced update, and a test fails the build if any other code tries.
- **Stamped writes, lookup before retry.** Every write carries its action ID. A worker that takes over an action in `sent` asks the world whether that ID already landed before writing again.
- **Leases.** A worker holds an action for a few seconds. A late write from a paused worker is refused.
- **Verified means checked.** A revoked key counts as verified only when it is gone from the list *and* auth with it fails.
- **The model proposes, code decides.** If CI renames its result field, Claude proposes the new name, code checks it, and `Verify` runs again. The model writes the retro too, and every claim has to cite actions that the code confirms in the ledger.
- **Recall.** The fix playbook finds past fixes with Atlas Vector Search, but only ones that were verified.

The details are in [docs/design.md](docs/design.md).

## Numbers

All numbers were measured on an Apple M3 (8 cores) with MongoDB Atlas Local 8.0 in Docker, on 2026-12-16.

| What | Result |
|---|---|
| Simulated campaigns in 30 s (`go test ./internal/sim -run TestSim -seeds=1000000 -budget=30s`) | 10,220 seeds |
| Worker crashes injected in those runs | 68,909 |
| Recoveries by lookup instead of a second write | 12,936 |
| Invariant violations | 0 |
| Record one action and walk it to verified, MongoDB (`BenchmarkAction/mongo`, 3 runs × 2,000) | p50 1.79–1.90 ms, p99 3.5–4.2 ms |
| The same, in memory | p50 1 µs, p99 4–9 µs |
| Rotation, worker killed after the new key lands, one late repo: once | 1 new key, old key revoked, every repo updated, 1 email |
| The same chaos, naive retrying script | 2 active keys (the retry created a second one) |

## Run it

```bash
docker compose up -d          # Atlas Local: replica set and vector search
make check                    # lint, vet, tests
go run ./cmd/server           # API on :8080
cd web && npm ci && npm run dev
```

Simulation: `go test ./internal/sim -run Sim -seeds=2000`, and replay one with `-seed=N`. End-to-end: `cd web && npm run e2e`.

## Layout

```
internal/ledger    actions, campaigns, the one state writer
internal/engine    drives actions, recovers crashed ones
internal/playbook  YAML DAGs with refs and fan-out
internal/world     the simulated AWS, GitHub and mailbox
internal/recall    verified fixes with vector search
internal/model     Claude: replay, daily cap, recorder
internal/retro     model retros checked against the ledger
internal/sim       deterministic simulation
internal/api       the demo API
playbooks/         rotate, fix, notify
web/               the site (Vite, React, TypeScript)
```
