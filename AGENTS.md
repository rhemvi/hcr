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

## Commits

- Follow [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/): `type(scope): description`. Scope is optional. Use types such as `feat`, `fix`, `docs`, `refactor`, `test`, and `chore`.
