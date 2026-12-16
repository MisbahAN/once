# Conventions

## Code
- Ponytail (full): smallest complete change, nothing speculative.
- Standard library first. Few dependencies.
- Should read hand-written: clean, minimal, no slop.
- Go: gofmt, go vet, golangci-lint, table-driven tests, `internal/` packages, errors wrapped with context, no globals except config.
- TS: strict mode, Biome.
- Clear boring names. Maps named keyToValue, e.g. `repoToSecret`.
- Comments only explain why, in one line. Doc comments only on exported API.
- A known shortcut: `// shortcut: <the limit>, <when to upgrade>`.
- Never cut: validation at trust boundaries, error handling that prevents data loss, security, accessibility.

## Git and PRs
- Commits and PR titles: 3–8 words, Conventional Commits, lowercase.
- Plain commits: no trailers (even co-author), no AI attribution.
- PR body: What / Why / Check / Skipped-risks, phone-readable, ends with `Closes #n`.
- Issues: 3–8 word title, 1–2 plain lines.
- Small PRs. Squash merge only after CI passes. Never force-push main.

## Numbers
- Every number on the site or in the README is measured, with the hardware and setup stated. Never invent one.
