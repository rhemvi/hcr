# HCR

**Start background tasks from your Taskfiles on this PC or a remote machine.**

Your background tasks keep running when you close your terminal. Open the dashboard with `hcr` from any directory to follow logs, restart a service or attach to a running terminal.

[Install](#install) · [Quick start](#quick-start) · [Remote machines](#run-tasks-on-a-remote-machine) · [Dashboard](#dashboard) · [Full docs](https://rhemvi.github.io/hcr-docs/)

HCR is under development. Commands may change before v1. For the latest development changes, try a [nightly build](https://github.com/rhemvi/hcr/releases/tag/nightly).

![HCR dashboard showing local storefront and payments tasks alongside analytics services on the remote machine mini, with mini/t2 selected](.github/dashboard.png)

HCR includes the [Task](https://taskfile.dev/) engine. Most existing Taskfiles work unchanged, including variables, dependencies and up-to-date checks.

| Command | What happens |
| --- | --- |
| `hcr build` | Run `build` in the foreground and wait for it to finish. |
| `hcr serve --detach` | Start `serve` in the background and get your prompt back. |
| `hcr --on mini -d /srv/api serve --detach` | Start `serve` in the background using the Taskfile in `/srv/api` on `mini`. |
| `hcr` | Open the dashboard to start and manage background tasks across projects and machines. |

When you start a task with `--detach` or from the dashboard, [Herdr Core](https://github.com/herdrdev/herdr-core) manages its terminals and retains its output. HCR calls this a **managed run**. Foreground runs don’t need Core and don’t appear in the dashboard.

For long-running services, add a [`ready` check](#start-a-service-before-its-dependents) so dependent tasks can start as soon as the service is ready.

## Install

### Install HCR

Download the archive for your platform and `checksums.txt` from the [latest release](https://github.com/rhemvi/hcr/releases/latest). Choose `linux` or `darwin` (macOS) and `amd64` (Intel/AMD) or `arm64` (including Apple silicon). The Task engine is built in, so you don’t need to install `task` or Go.

For example, on Linux amd64, run these commands in an empty directory:

```sh
release=https://github.com/rhemvi/hcr/releases/latest/download
curl -fLO "$release/hcr_linux_amd64.tar.gz" &&
  curl -fLO "$release/checksums.txt" &&
  sha256sum --check --ignore-missing checksums.txt &&
  tar -xzf hcr_linux_amd64.tar.gz hcr &&
  install -Dm755 hcr "$HOME/.local/bin/hcr"
```

Make sure `$HOME/.local/bin` is on your `PATH`. Run `hcr --version` to see which commit you installed. Keep the executable in place while background tasks are running.

### Set up Herdr Core for background tasks

Run `hcr` in an interactive terminal. If the server is stopped, HCR offers to start it. If HCR also cannot find `hc` or `herdr-core` on your `PATH` or in `~/.local/bin`, it offers to install and start Herdr Core. Enter `y` or `yes` to continue. Pressing Enter declines.

On Linux and macOS, HCR uses `curl` to download the [official installer](https://github.com/herdrdev/herdr-core/blob/d21484342a1431b018f41e753b328ad049983649/distribution/install.sh), verifies its SHA-256 checksum, and runs it for version 0.1.23 with `~/.local/bin` as the install directory. Add that directory to your `PATH` to use `hc` directly.

HCR reuses a listening Core server without prompting. `-y` or `--yes` can start an already installed Core, but **never authorizes installation**. With redirected input or stderr, HCR skips interactive setup. For CI, [install Core manually](https://github.com/herdrdev/herdr-core#install) and run `hc server start` before starting background tasks. Foreground tasks and Taskfile inspection work without Core.

Only run Taskfiles you trust. Access to Core’s socket allows commands to run as the Core account.

## Quick start

If you already have a Taskfile, run `hcr --list` in its directory and pick a task to start with `--detach`. No HCR configuration file is required.

To try it from scratch, save this as `Taskfile.yml` in an empty directory. This example uses Python 3 to serve the directory on localhost.

```yaml
version: '3'

tasks:
  serve:
    desc: Serve this directory on http://127.0.0.1:8080
    cmds:
      - python3 -m http.server 8080 --bind 127.0.0.1
```

```sh
hcr serve --detach
cd ~
hcr
```

Once the server starts, open [http://127.0.0.1:8080](http://127.0.0.1:8080) to generate a log entry. `--detach` returns as soon as Core accepts the run, so check the logs if the server doesn’t respond.

1. Select `serve` under **Other projects** and press `Enter` to see the request.
2. Press `a` to attach to the live terminal. Press `Ctrl+]` to return without stopping the server.
3. Press `Esc` to return to the cards if needed, then `q` to quit. Reload the page to see that the server is still running.

To stop the server, reopen `hcr`, select `serve` and press `s`. Or use the CLI from any directory. Run `hcr ls` and find `serve` by its project path. Replace `t7` below with its terminal address.

```sh
hcr logs t7
hcr kill t7
```

## Run tasks on a remote machine

HCR uses machines registered with your local Herdr Core session, including machines added through Herdr Desktop. To add an SSH host yourself, run `hc machine add mac-mini --name mini`. Check the connection with `hc machine ls`.

Install HCR on both machines and put `hcr` on the remote Core server’s `PATH`. The project, Taskfile and dependencies must already be on the remote machine. HCR uses the remote environment. It doesn’t copy files or forward local environment variables.

Remote launches require `--detach`. For example, to start `serve` on `mini` and check its state from this PC, run

```sh
hcr --on mini -d /srv/api serve --detach
hcr ls
```

Use an absolute path or a path relative to the remote home directory. Omitting `-d` selects that home directory for launches and restarts by name. To restart the service by name, run `hcr restart --on mini -d /srv/api serve`.

A successful submission means the remote Core session accepted the run. The task can still fail. If submission times out or the connection drops, check `hcr ls` before retrying.

Open `hcr` locally. **All** and **Remote** show remote tasks grouped by machine and project while they run, start or wait for dependencies, including tasks launched directly on that machine. By default, groups disappear when their last active task finishes or the machine disconnects. HCR does not scan remote directories.

Press `Enter` for live output, `a` to interact and `Ctrl+]` to return to the dashboard. Use `s` to stop a task or cancel a waiting run. Press `R` to restart a primary task from its project’s default Taskfile. Restart uses the task name and current defaults. It does not replay the original arguments. For CLI commands, replace the example addresses below with addresses from `hcr ls`. Press `Ctrl+]` to leave the attached terminal before restarting.

```sh
hcr attach mini/t7
hcr restart mini/t7
hcr ls                    # Find the new address after a restart
hcr kill mini/t12
```

### Stop tasks and clear history remotely

Without `--on`, these commands affect only this PC. To target one connected machine, replace `desktop` with its name from `hc machine ls`. Remote cleanup is available only in the CLI.

**Remote `down` and `clean-history` take effect immediately without confirmation.** Check the machine and path first.

| Command | Effect on `desktop` |
| --- | --- |
| `hcr down --on desktop -d /srv/api` | Stop running and pending tasks in this project. Keep history. |
| `hcr clean-history --on desktop -d /srv/api build` | Delete finished results and logs for `build` in this project. |
| `hcr clean-history --on desktop -d /srv/api` | Delete finished results and logs for this project. |
| `hcr clean-history --on desktop --all` | Delete finished results and logs for every project. |
| `hcr kill-all --on desktop` | Preview active runs across all projects and ask for confirmation before stopping them. |
| `hcr kill-all --on desktop --clean` | Confirm stopping all runs and deleting all finished results and logs, including earlier runs. |

For remote `down` and project-specific `clean-history`, supply `-d DIR`. Clearing history leaves active runs intact. If the machine or active runs change before you confirm `kill-all`, review the new preview.

Remote `down`, `clean-history` and `kill-all` reject `-y` and `--yes`. A missing or disconnected machine never triggers local cleanup. If a connection drops during an operation, check the remote state before retrying. Dashboard bulk shortcuts remain local.

### Register a remote project

Register a project to keep its idle tasks and latest results visible in the dashboard after its last task finishes.

```sh
hcr project add --on mini /srv/payments
hcr project ls
hcr project ls --on mini
```

For `project add` and `project remove`, the directory identifies the project. Pass it directly, without `-d`. For a task, `-d` selects the working directory: `hcr --on mini -d /srv/payments serve --detach`.

`add` reads the remote project's public tasks without running its commands. It defaults to the remote home directory and resolves relative paths from there. HCR stores the canonical path and Core machine ID in the local Core session. A machine rename keeps the registration; reusing the alias for another machine does not transfer it.

On a connected machine, select a registered task in **All** or **Remote**. Press `s` to start it with the remote defaults or `Enter` to inspect retained output. HCR periodically refreshes task definitions.

Run `hcr project remove --on mini /srv/payments` to remove the registration. Running tasks and logs stay intact. Use the absolute path from `project ls` if you registered multiple projects on one machine. Use the listed machine ID instead of the alias to remove an orphaned registration.

## Dashboard

Run `hcr` from any directory. The dashboard groups tasks by machine and project, treating separate Git worktrees as distinct projects. Task cards update when Core reports a terminal or task progress change, including runs started from another shell. If Core disconnects, the dashboard marks the cards stale and refreshes them automatically when it reconnects.

Use `Tab` and `Shift+Tab` to switch views:

- **All** shows the current project first, active tasks from other local and remote projects, and idle and finished tasks from registered remote projects.
- **Project** shows the current project’s tasks, including idle and finished tasks.
- **This PC** shows running and pending tasks across all projects on this computer.
- **Remote** lists machines and their connection states, active remote tasks and tasks from registered paths. Use `PgUp` and `PgDn` to browse up to five machines per page without moving the selected task. On shorter screens, fewer machines fit.

### Keyboard shortcuts

| Key | Action |
| --- | --- |
| Arrow keys or `h` `j` `k` `l` | Select a task. The footer shows its name, directory and description. |
| `/` on cards | Filter by task name or description. |
| `m` / `p` | Filter by machine (`local` or a remote name) / project path. |
| `s` | Start a local or registered remote task, or stop the selected running or pending task. |
| `R` | Restart a local task or an active remote primary task. |
| `Enter` / `Esc` | Open the selected task’s logs / return to the cards. |
| `↑` `↓` or `k` `j` | Scroll logs. Scrolling up pauses the view, not the process. |
| `/` in logs | Pause and search output. `n` / `N` jump to the next / previous match. |
| `g` / `G` | Jump to the top / clear log search and resume following live output. |
| `a` / `Ctrl+]` | Attach to a live terminal / detach without stopping it. |
| `d` | Review and confirm stopping the current project in All or Project. |
| `c` | Clear the selected local task’s finished history from its card or logs. |
| `C` | Confirm clearing the current project’s finished history in All or Project. |
| `?` | Show keyboard shortcuts from cards or logs. Scroll with ↑/↓ and close with `Esc` or `?`. |
| `r` / `q` | Refresh / quit the dashboard without stopping tasks. |

Filters combine and ignore case. Press `Enter` to apply, `Ctrl+U` to erase the query or `Esc` to cancel editing. Press `Esc` on the cards to clear filters. The dashboard shows uptime for running commands and duration for finished commands when Core provides timestamps.

**`d` and `C` act on the project where you opened HCR.** Check the project path, then press `Enter` to confirm or `Esc` to cancel. Both shortcuts are disabled in This PC and Remote, with filters applied, or when a remote task is selected. To preview and confirm a shutdown across all local projects, use `hcr kill-all`.

### Task status and logs

Starting and stopping turn the card yellow immediately. HCR ignores repeat requests until Core confirms the change. Running and ready tasks are green, failed tasks are red, and idle or stopped tasks are gray.

`Enter` shows the selected run’s commands in execution order with their terminal addresses, output and results. Overlapping runs have separate cards while active. Once all runs finish, the dashboard shows the one that finished last. Dependencies have their own cards. If Task’s checks pass and it skips the commands, the card turns green and shows **Up to date**. The log view shows Task’s message instead of old output. Silent mode suppresses the message, not the status.

While the selected command is running, the dashboard observes its terminal without taking keyboard control. Colors and progress updates appear as the command writes them. Scrolling up freezes the view. Press `G` to reconnect to the live tail. Finished commands use Core’s plain-text history, even if you watched them run. If streaming is unavailable, the dashboard falls back to text snapshots and retries.

### Nested tasks and failures

When a command calls another task, each parent shows **Waiting** and names the task it is waiting for. For example, while `deploy` calls `build` and `build` calls `compile`, both `deploy` and `build` stay visible. Earlier command logs from the current run remain available.

Stop any waiting parent with `s` or `hcr kill TASK` to cancel the entire run, including the remaining commands. To choose between waiting runs of the same task, use `hcr kill ADDRESS` with the coordinator address shown on the card or in `hcr ls`.

With `ignore_error: true`, the command log marks the nonzero exit as ignored, even for silent commands or when a later command fails. The card shows **Completed** if the task succeeds. If failfast stops parallel instances of the same task, the final card shows the failure that triggered cancellation. Each command keeps its own result in the logs.

## Clear finished history

These examples affect only this PC. See [remote cleanup](#stop-tasks-and-clear-history-remotely) for other machines.

```sh
hcr clean-history frontend:install  # One task in the current project
hcr clean-history                   # The current project
hcr clean-history --all             # All local HCR projects in this Core session
```

Clearing **one task** removes its finished results and terminal logs immediately, just like the dashboard’s `c` shortcut. Clearing a project or all local projects asks for confirmation. Cleared tasks return to **Not started**. Running tasks and their active dependencies keep their history. Clearing one task leaves other tasks from the same run intact.

`C` targets the project where you opened the dashboard, even if another local project’s card is selected. `clean-history` never stops a process. Cleanup leaves Task’s `.task` fingerprint cache intact, so a task may still be up to date the next time it runs.

To **stop all local HCR runs and clear their history**, use `hcr kill-all --clean`. One confirmation covers both actions across all projects, including previously finished runs. If nothing is running, you can still confirm cleanup. Plain `hcr kill-all` keeps history.

For **local** cleanup and shutdown in scripts, explicitly pass `-y` or `--yes` to approve the action. If confirmation is needed and input or output is redirected, or input ends before an answer, HCR exits with an error instead of assuming consent. `TASK_ASSUME_YES` applies to Task prompts, not HCR confirmations. Dashboard confirmations are independent.

```sh
hcr clean-history -y           # Clear this project's finished history
hcr clean-history --all -y     # Clear finished history in all local projects
hcr kill-all -y                # Stop all local runs, keeping history
hcr kill-all --clean -y        # Stop all local runs and clear history
```

## Inspect tasks from the shell

```sh
hcr ls --json
hcr logs api --tail 200
hcr logs t7 --follow
hcr logs mini/t7 -f
hcr doctor
hcr doctor --on mini
```

`ls` shows active tasks across all projects, not just the current directory. Text output warns on stderr when a machine is unavailable or its results are incomplete. JSON has `tasks` and `machines` arrays. A task includes `machine` (empty for local), `project`, `task`, `terminal`, `state` and, when available, `created_ms`. Check each machine's `state` and `partial` before assuming that no tasks are running.

`logs` prints retained output across commands without attaching. Use a task name in the current project, `-d DIR` for another local project, or a terminal address. `--tail N` limits the initial output across commands; `--tail 0 -f` follows new output only. `Ctrl+C` ends following without stopping the task.

`doctor` checks the current Taskfile if present, the Core socket and remote HCR compatibility. `--on` limits the remote checks to one machine. Diagnostics do not install or start Core. A failed check returns a nonzero exit code.

## Command line

Task names are scoped to the selected project. HCR looks for a Taskfile in the current directory, not its ancestors. Use `-d` to select a different project without changing directories.

```sh
hcr --list                         # List tasks with descriptions
hcr --list-all                     # List all public tasks
hcr --dry build                    # Preview commands without running them
hcr build                          # Run in the foreground
hcr --watch build                  # Watch and rebuild locally
hcr --status build                 # Check whether a task is up to date
hcr -d ~/projects/api serve --detach
hcr -d ~/projects/api restart serve
hcr -d ~/projects/api down         # Cancel pending work and stop this project
hcr kill-all                       # Preview and confirm across HCR projects
```

`hcr build` is shorthand for `hcr run build`. Use `run` when a task shares a name with an HCR command: `hcr run down --dry` previews the Taskfile task, while `hcr --dry down` is rejected. `hcr up` is an ordinary task invocation.

Use `hcr --help` for the overview and `hcr COMMAND --help` for command-specific flags. Options can go before or after their command, for example `hcr --on mini doctor` and `hcr doctor --on mini`. `-f` means **follow** for `logs` and **force** for Task. `--list` shows Taskfile definitions; `ls` shows active runs.

`kill` stops one task. `down` stops the selected project. `kill-all` previews runs across all projects on the target machine and asks for confirmation if there is work to stop or cleanup was requested. See [remote shutdown and cleanup](#stop-tasks-and-clear-history-remotely) for the required flags.

`kill-all`, `clean-history --all` and `ls` reject `-d`/`--dir`. To target one project, use `hcr down -d DIR` or `hcr clean-history -d DIR`. For `kill`, `attach` and `logs`, `-d` selects where to look up task names; it does not restrict terminal addresses.

### Watch mode and status checks

Run `hcr --watch build` in the foreground to rebuild on file changes. Detached runs, dashboard actions and remote runs ignore Task’s `--watch` flag and `watch: true` setting and run once. HCR displays a notice on stderr or in the dashboard footer. Commands that implement their own watching, such as `npm run dev`, still work in the background.

Use `hcr --status build` to check freshness. HCR rejects `--status` with `--detach`.

### Task compatibility

Release builds read Taskfiles and includes from disk on the machine running the task. [Build from source](#build-from-source) to load Taskfiles over HTTP(S) or Git.

HCR reads `.taskrc.yml` and `TASK_*` settings. Run `hcr run --help` to see the Task flags available in your build. See the [official Task documentation](https://taskfile.dev/docs/guide) for variables, includes, dependencies, `dir`, `env`, `sources` and `generates`.

Listing, summaries, completion and dry runs don’t need Core. These inspections skip shell expressions and remote downloads, so `hcr --list --json` omits status checks. Use `hcr --init` to create a Taskfile.

For colored listings, `--color=true` forces color even in a pipe and `--color=false` disables it. A nonempty `NO_COLOR` always disables color. Otherwise the flag takes precedence over `TASK_COLOR`, then `.taskrc.yml`, then `FORCE_COLOR`, `CI=true` and terminal detection.

### Shell completion

For Zsh, run this in your current shell or add it to `~/.zshrc` after `compinit`:

```zsh
source <(hcr --completion zsh)
```

If your Zsh setup doesn’t already initialize completion, run `autoload -Uz compinit && compinit` before the `source` line.

- Type `hcr ` (with a trailing space) and press `Tab` twice to list public tasks from the current directory’s Taskfile.
- Type `hcr go` and press `Tab` twice to narrow the list to names starting with `go`, such as `go:build` and `go:run`.

Suggestions update when you switch directories. For Bash, use `source <(hcr --completion bash)`.

## Start a service before its dependents

Normally, Task waits for a dependency to finish successfully. That doesn’t work for a database that needs to keep running. HCR’s `ready` extension lets dependent tasks start as soon as the service passes a startup check.

```yaml
version: '3'

tasks:
  database:
    desc: Start the local PostgreSQL database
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
```

In a project with an initialized PostgreSQL data directory and a migration command, `hcr migrate --detach` starts PostgreSQL, waits for `pg_isready` to succeed, then runs the migration. The database stays running after the migration finishes.

If a task or any of its dependencies uses `ready`, start it with `--detach` or from the dashboard. HCR never silently switches a foreground task to Core. Independent dependencies can run concurrently. Commands in `cmds` run in order, and the readiness check applies to the final executable command.

Choose one strategy:

| Example | Success condition |
| --- | --- |
| `ready: {cmd: 'pg_isready'}` | A probe exits zero in the service’s working directory and environment. |
| `ready: {tcp: '127.0.0.1:5432'}` | A TCP connection succeeds. |
| `ready: {http: 'http://127.0.0.1:8080/health', status: 200}` | An HTTP GET returns the expected status (default `200`). |
| `ready: {log: 'accepting connections'}` | Core's retained terminal output contains the text. |
| `ready: {started: true}` | Core reports the process live, without an application-level check. |

If separate runs request the same service in one project during startup, only one runs its preparation commands. The others wait for readiness. If startup fails, their dependents stay blocked. A later run can retry.

The default interval is `1s` and the timeout is `30s`. Exiting before readiness fails even with exit code zero. A timeout blocks dependents and stops a newly launched service, but keeps its output. HCR checks a reused service again without killing it on timeout.

Readiness is a startup check, not continuous monitoring. A later failure doesn’t stop dependents that have already started. If a command starts a service outside Core’s terminal, such as `docker compose up -d`, stopping the task won’t stop that service.

## How managed runs work

For each background run, HCR starts a coordinator that loads the Taskfile and records progress and command references in a versioned Core document. Core owns the terminals and their output. Editing the Taskfile affects new runs, not a workflow already in progress.

Parallel calls to the same job run in separate terminals, even when they have the same task name. Task's `run: always` (the default), `when_changed` and `once` decide which calls execute. Use the terminal addresses in `hcr ls` to attach to or stop individual calls. Services with `ready` still reuse an existing live instance.

Dashboard text snapshots include the terminal screen and up to 100 lines of history. `hcr logs` and log readiness checks use all scrollback still retained by Core. HCR keeps references to up to 64 recent commands per task, subject to Core’s document size and retention limits. Older runs without command metadata show the last terminal’s output. Task’s `silent` and secret masking apply to announcements, not to what a program prints.

HCR connects directly to Core’s private Unix socket. `HC_SOCKET` overrides the socket setting in Core’s `config.toml`. Otherwise HCR uses the session selected by `HC_SESSION` (default `default`).

## Development

### Build from source

Use Go 1.26.8 or newer:

```sh
git clone https://github.com/rhemvi/hcr.git
cd hcr
go build -tags no_remote -o .bin/hcr ./app/hcr
export PATH="$PWD/.bin:$PATH"
```

Release builds and `task go:build` use `no_remote`. Taskfiles and includes are read locally on the machine running the task, including when you use `--on`. To enable HTTP(S) and Git Taskfiles and their download, cache and TLS flags, omit `-tags no_remote` when building from source.

### Releases

Pushes to `master` and new version tags share one release workflow. After CI passes, four parallel jobs build archives for Linux and macOS on amd64 and arm64 using the pinned dependencies with `GOWORK=off`. A final job collects all four archives and generates `checksums.txt`.

For `master`, the job updates the rolling `nightly` prerelease only if the commit is still at the tip of the branch. For a version tag, [GoReleaser](https://github.com/goreleaser/goreleaser) publishes the archives and SHA-256 checksums with a changelog.

Maintainers publish versioned releases by pushing a new `vMAJOR.MINOR.PATCH` tag. For example, to publish a patch release from the current commit, run

```sh
git tag -a v0.1.1 -m "HCR v0.1.1"
git push origin v0.1.1
```

To try packaging locally without publishing, run `GOWORK=off goreleaser release --snapshot --clean`. The archives appear in `dist/`.

### Work on the Task fork

HCR keeps the upstream `github.com/go-task/task/v3` import path. The `replace` directive in `go.mod` pins a commit from [HCR’s Task fork](https://github.com/rhemvi/task/tree/hcr), which provides the shared CLI, execution hooks and `ready` support. A normal build downloads the pinned version automatically.

Run `task go:test` or the `go test` commands in [Taskfile.yml](Taskfile.yml) to test HCR and the fork integration. To build the standalone Task CLI, run `go build -o .bin/task-cli github.com/go-task/task/v3/cmd/task`.

Run `task go:qa` or `HCR_LIVE_QA=1 go test -count=1 -run '^TestQA' ./app/hcr` with `hc` and `curl` on your `PATH` to check job execution, parallel task visibility, caching and service readiness. The tests build HCR in a temporary directory, start a private Core session and stop it afterward.

To work on both repositories, run these commands once from the HCR root:

```sh
git clone --branch hcr https://github.com/rhemvi/task.git task
go work init . ./task
```

The workspace uses `./task` directly, including uncommitted changes. Git ignores the checkout and workspace files. Run `go list -f '{{.Dir}}' github.com/go-task/task/v3` to see which copy is active. Use `GOWORK=off go build -tags no_remote ./app/hcr` and `GOWORK=off task go:test` to check the pinned version before release.

## License

HCR is licensed under the [MIT License](LICENSE).
