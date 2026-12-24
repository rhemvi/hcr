# Project conventions

## Architecture

- `app/hcr/main.go` wires the application. `app/` is the outer layer. It handles terminal input, asynchronous work and rendering. It may import `business/` and `foundation/`. Keep domain rules out of the UI.
- `business/` holds domain types, rules, and use cases, organized by domain and independent of Bubble Tea and startup. It may import `foundation/`, never `app/`.
- `foundation/` holds reusable infrastructure such as the local Herdr Core transport. It must not import `app/` or `business/` or contain domain rules.
- Keep SQL assets in `sql/` outside the Go onion.

## Go conventions

- Comments are allowed only immediately above functions or methods. Keep them short. No comments inside function bodies.
- Give variables and functions descriptive names that explain their purpose. Keep package names short and lowercase, and export fields only when callers or serialization need them.
- Load configuration at the entry point. Pass each component only what it needs.
- Keep socket I/O in Bubble Tea commands, not in `Update` or `View`. Only Herdr Core starts and stops processes.

## Accepted QA findings

We reproduced and reviewed these behaviors and decided to leave them unchanged. If you observe one again, acknowledge it once under **Known issues observed** in the QA report, for example: “#3 — cached service skipped. Previously reviewed; intentionally ignored.” Include only what you actually observed. Do not count it as a new finding, propose a fix, or ask for another decision. Report a materially different trigger or impact as new and explain the difference.

- **#2 — Timestamp retry after failure.** A failed `method: timestamp` job that leaves partial outputs newer than its inputs can be skipped on retry. This does not cover checksum retries.
- **#3 — Cached service skips readiness.** Unchanged `sources` or a passing `status` check can let Task skip a stopped service before `ready` runs. Keep caching on a separate build job. A service with `ready` alone or `ready` plus only `generates` must still restart.
- **#6 — Preserved file timestamps.** An up-to-date run can advance Task’s timestamp marker. A changed input newer than the output but older than that marker can then be missed by `method: timestamp`.
- **#7 — Task name and terminal address collide.** `hcr kill` and `hcr attach` resolve a local task name before a matching terminal address. An ambiguous identifier can target the other process.
- **#8 — Parent status excludes dependencies.** `hcr --status parent` can report up to date while a dependency is stale. An actual run must still evaluate the dependency before the parent.

## Commits

- Follow [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/): `type(scope): description`. Scope is optional. Use types such as `feat`, `fix`, `docs`, `refactor`, `test`, and `chore`.
