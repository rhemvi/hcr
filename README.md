# HCR

HCR runs [Task](https://taskfile.dev/) projects in your terminal by default. Use `--detach` or start a task from the dashboard to run it in [Herdr Core](https://github.com/herdrdev/herdr-core). Open `hcr` anywhere to monitor managed tasks across projects in the same local Core session.

## Install

Build on Linux with Go 1.26.8 or newer. Foreground tasks need neither Core nor a separate `task` binary.

```sh
go build -o .bin/hcr ./app/hcr
export PATH="$PWD/.bin:$PATH"
```

For the dashboard and managed execution, start Core separately with `hc server start` (tested with `hc` 0.1.23).

Keep the executable at that path while running detached workflows. HCR uses Core's private Unix socket, not an HTTP server or `hc` subprocess. `HC_SOCKET` overrides Core's `config.toml` socket setting; otherwise HCR uses the session socket (`HC_SESSION`, default `default`). Socket access permits execution as the Core account. Use only trusted Taskfiles.

## Run a project

Use `Taskfile.yml` in the current directory. No separate HCR config or required task name. Standard Task commands, variables, includes, `dir`, `env` and `deps` use the Task runtime. To migrate a previous `.hcr.toml` entry, turn its `id` into a task name and its `argv` into a **shell command** in `cmds`. Quote literal arguments: Task interprets shell syntax.

```yaml
version: '3'

tasks:
  build:
    desc: Build the API
    cmds:
      - go build -o .bin/api ./app/api

  database:
    desc: Start the local database
    cmds:
      - postgres -D ./data
    ready:
      cmd: pg_isready -h 127.0.0.1 -p 5432
      interval: 1s
      timeout: 30s

  migrate:
    deps: [database]
    cmds:
      - go run ./cmd/migrate

  backend:
    desc: Serve the API
    deps: [build, migrate]
    cmds:
      - ./.bin/api
```

```sh
hcr --list                 # Show described tasks using Task's colors and formatting
hcr --list-all             # Discover public tasks
hcr --dry backend          # Inspect without running commands
hcr build                  # Run in this terminal
hcr backend --detach       # Submit and return; observe with hcr
hcr ls                     # List active tasks globally
hcr attach backend         # Interact with a local task (Ctrl+] detaches)
hcr attach t7              # Use an owned address from another directory
hcr restart backend        # Restart using the current Taskfile
hcr kill backend           # Stop the selected task
hcr down                   # Cancel pending work and stop this project
hcr kill-all               # Preview and confirm across HCR projects
```

Foreground tasks use your shell's environment, input and output. They don't appear as runs in `hcr ls` or the dashboard, and HCR's stop and restart commands don't control them. `hcr --watch build` and `hcr --status build` also run locally. Managed tasks keep running when you close the dashboard.

Use `hcr run down` to invoke a Taskfile task whose name collides with an HCR command. `hcr up` is an ordinary task invocation, not a built-in shortcut. `-d` selects a project directory. See `hcr --help` for supported flags. HCR looks only in the selected directory, never in its ancestors. You don't need a Taskfile to view or stop managed tasks.

HCR uses Task's CLI flags, `.taskrc.yml` and `TASK_*` settings. Task names appear in green on a color terminal. Use `hcr --list --color=false` to turn colors off or `--color=true` to force them in a pipe. As in Task v3.55.0, a nonempty `NO_COLOR` disables color even with `--color=true`. Otherwise the flag takes precedence over `TASK_COLOR`, then `.taskrc.yml`, then `FORCE_COLOR` or `CI=true` and terminal detection.

Listing, summaries, completion and dry runs need no Core connection. These inspections skip shell expressions and remote downloads, so `--list --json` omits status checks. `hcr --completion bash` generates completions for HCR; `hcr --init` creates a Taskfile.

## Readiness

`ready` requires managed execution, even when it appears on a dependency. In the example above, `hcr backend` reports that `database` requires managed execution. Use `hcr backend --detach` or start `backend` from the dashboard. HCR never switches a foreground task to Core automatically.

Without `ready`, dependents wait for successful completion. Independent dependencies can run concurrently; commands in `cmds` run in order. With `ready`, the final executable command releases dependents while still running once its probe succeeds.

Choose one strategy:

| Example | Success condition |
| --- | --- |
| `ready: {cmd: 'pg_isready'}` | Probe command exits zero in the service's working directory and environment |
| `ready: {tcp: '127.0.0.1:5432'}` | A TCP connection succeeds |
| `ready: {http: 'http://127.0.0.1:8080/health', status: 200}` | HTTP GET returns the expected status (default 200) |
| `ready: {log: 'accepting connections'}` | The text appears in recent terminal output |
| `ready: {started: true}` | Core reports the process live; no application-level check |

`interval` defaults to `1s`, `timeout` to `30s`. A readiness timeout stops a newly launched service, keeps its output and blocks dependents. A reused service is checked again but not killed on a new run's timeout. Exiting before readiness fails even with exit code zero. Readiness is a startup gate, not continuous monitoring; a later failure does not stop already-running dependents. A detached service started outside Core's PTY (for example `docker compose up -d`) is not stopped by killing the task.

## Dashboard

`Tab` cycles through project views. `Shift+Tab` goes back. Each project has its own heading and activity counts.

- **All** (default): the current project's tasks first, then tasks from active runs in other projects.
- **Local**: only the current project, including idle and finished tasks.
- **Global**: running and pending tasks across the connected Core session, including the current project. No local Taskfile is required.

Arrow keys or `h j k l` select a card. `Enter` shows logs, `Esc` returns, `a` attaches interactively, and `Ctrl+]` detaches. `s` starts a local task or stops the selected run, `R` restarts locally, `r` refreshes and `q` quits.

The footer shows the selected task's name, directory and description when available. Starting and stopping turn the card yellow immediately. Repeated start or stop requests are ignored until Core confirms the change. Running and ready tasks are green, failed tasks are red, and stopped or idle tasks are gray.

When Task skips a run because its checks pass, the card shows **Up to date** in green. `Enter` shows Task's up-to-date message instead of logs from a previous run. Silent mode suppresses the message, not the status.

In All and Local, `d` runs `hcr down` **without confirmation**. It cancels startup and stops managed tasks in the project where HCR was opened, even if another project's card is selected. It is disabled in Global. Use `hcr kill-all` for a cross-project shutdown with confirmation.

`Enter` shows only the selected task's latest managed execution. Commands appear in execution order with their terminal addresses, retained output and results. Task's `silent` and secret masking apply to announcements, not to what a program prints. Dependencies have their own cards. Failed readiness checks and blocked tasks show the reason even when no command ran.

Use `↑`/`↓` or `k`/`j` to scroll, `g` to jump to the top and `G` to resume following live output. Scrolling up pauses the view, not the application. Use `a` to send input to the live application instead.

Core owns the PTYs and output. HCR reads each terminal's screen and up to 100 lines of history. A coordinator loads the Taskfile once per run and records progress and command references in a versioned Core document, not a copy of the logs. HCR keeps up to 64 recent commands per task, subject to the document size budget and Core retention. Older runs without command metadata show the last terminal's output. Closing the dashboard does not stop work. Taskfile changes affect new runs, not a graph already in memory.

## Development

HCR imports `github.com/go-task/task/v3`. The `replace` directive in `go.mod` pins a commit from the [Task fork's `hcr` branch](https://github.com/rhemvi/task/tree/hcr) for the shared CLI, execution hooks and `ready` support. A normal build downloads the pinned version automatically.

To work on both repositories, run these commands once from the HCR root:

```sh
git clone --branch hcr https://github.com/rhemvi/task.git task
go work init . ./task
```

The workspace uses `./task` directly, including uncommitted changes. The checkout and workspace files are ignored by Git. Run `go list -f '{{.Dir}}' github.com/go-task/task/v3` to see which copy is active. Use `GOWORK=off go build ./app/hcr` and `GOWORK=off task go:test` to check the pinned version before release.

Run `task go:test` or the `go test` commands in `Taskfile.yml` to include the fork's integration tests. Build the standalone Task CLI with `go build -o .bin/task-cli github.com/go-task/task/v3/cmd/task`.
