# Design

once runs a recovery as a campaign: a playbook of small steps, each recorded as an action in a ledger before it touches the outside world. Workers are disposable. Any of them can die at any point, and the next one picks up from the ledger without repeating a write or skipping one.

## The pieces

| Package | Job |
|---|---|
| `internal/ledger` | Actions and campaigns in MongoDB (or memory for tests). The only code that writes `action.state`. |
| `internal/playbook` | Parses YAML playbooks into a DAG with `${refs}` and `fanOut`. |
| `internal/engine` | Materializes steps, drives actions through adapters, recovers in-flight ones, finishes campaigns. |
| `internal/world` | A simulated AWS account, GitHub org and mailbox, one document per sandbox. The adapters run against it. |
| `internal/recall` | A memory of verified fixes, searched with Atlas Vector Search. |
| `internal/model` | Claude, behind a replay layer and a daily cap. |
| `internal/retro` | The model explains a finished campaign. Code checks every claim. |
| `internal/naive` | The obvious retrying script, for comparison. |
| `internal/sim` | Deterministic simulation: seeded crashes, retries and late repos. |
| `internal/api` | The HTTP API behind the site. One Vercel function serves it. |

## The action state machine

```
intended ──▶ sent ──▶ receipt ──▶ verified
   │          │          │
   ▼          ▼          ├──▶ unknown ──▶ verified
 failed     failed       │       └──────▶ failed
                         └──▶ failed
```

- **intended**: planned, nothing sent.
- **sent**: a worker holds the lease and may have written.
- **receipt**: the outside world acknowledged the write.
- **unknown**: the effect could not be confirmed either way, yet.
- **verified**: an independent check saw the effect.
- **failed**: it did not happen and will not be retried.

## Invariants

1. **One writer.** Only `ledger.Transition` changes `action.state`. Each transition is a fenced `FindOneAndUpdate` on `{_id, state: from}`. Two workers racing for one action cannot both win. `TestOnlyTransitionWritesState` fails the build if any other code sets the field.
2. **Stamped writes.** Every write to the outside world carries its action ID: a key tag, a secret's `writtenBy`, a mail header, a PR branch. The ID is derived from `campaign/step/item`, so a step materialized twice yields the same action.
3. **Look before retry.** A worker that finds an action in `sent` asks the adapter's `Lookup` whether a write with that ID already landed. If it did, the worker records the receipt and skips `Execute`. This is how a key created just before a crash is not created again, which matters because IAM allows only two keys per user.
4. **Leases with deadlines.** A worker holds an action for a short lease. The deadline also rides in the context, and the simulated world refuses writes that arrive after it. A paused worker cannot land a stale write after another worker has taken over.
5. **Verified means checked.** Only an adapter's `Verify` moves an action to `verified`. Revoking a key is verified when the key is gone from the list *and* authentication with it is rejected. A receipt alone is never enough.
6. **Late consumers.** The rotate playbook searches again right before revoking. Any repo that started using the old key mid-run is updated before the key dies.
7. **The model proposes, code decides.** When `Verify` can't read CI because a field was renamed, a resolver asks Claude for the new field name. Code checks that the field exists and is a string, applies it, and runs `Verify` again. The model never marks anything verified.
8. **Recall only what was verified.** The fix playbook searches past fixes with vector search, filtered to `verified: true`. A fix is promoted into recall inside the same Mongo transaction that verifies the merge, so an unverified fix never becomes searchable.
9. **Claims cite evidence.** A retro claim has a kind (`verified`, `recovered`, `adapted`, `retried`, `failed` or `other`) and cites actions. Code marks it supported only if every cited action exists and at least one shows that kind in the ledger.

## Crashes

The engine has three named crash points: after `sent` but before execute, after the write but before the receipt, and after the receipt but before verify. Tests and the simulator kill a worker at each one with a panic. A fresh worker must then finish the campaign with every effect landing exactly once. `go test ./internal/sim -run Sim -seeds=N` runs N seeded campaigns with random crashes, transient errors and late repos, and checks every invariant against the world afterwards. Any failing seed replays exactly with `-seed=N`.

## The site

Each visitor gets a sandbox cookie and their own simulated world, which expires after 24 hours (TTL indexes on every collection). The browser is the clock. Every second it calls `POST /api/campaigns/{id}/tick`, which runs one short-lived worker that drives one action. "Kill worker" arms a crash at the next write. The worker dies mid-action and the response reports `exited 137`. The next tick after the lease expires recovers it.

The public site never calls the model live. It replays recorded answers keyed by a hash of the request, and labels them "recorded model response". Retro prompts cite actions by position (`a1`, `a2`, …) rather than by ID, so one recording fits every campaign with the same shape. `make record` regenerates the recordings with a signed-in `claude` CLI. Requests are rate limited per sandbox and per IP with Mongo counters, and bodies are capped at 4 KiB.

## Guardrails

House rules are enforced by tools, not by prose:

- `golangci-lint` with `depguard` keeps layers apart. The ledger can't import the engine. Core packages can't import the simulator or `math/rand`.
- `forbidigo` bans `time.Now`, `time.Sleep`, `os.Getenv`, `fmt.Print*` and the default HTTP client outside `cmd/`, `api/` and tests. Clocks and clients are injected, so every test is deterministic.
- `internal/arch` tests reject multi-line comments and commented-out code.
- CI blocks AI attribution trailers and a list of banned words.
