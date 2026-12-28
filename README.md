# HCR

**Start background tasks from your Taskfiles on this PC or a remote machine.**

Close your terminal and your tasks keep running. Open `hcr` from any directory to follow logs, restart a service or attach to a running terminal.

[Install HCR](#install-hcr) · [Full documentation](https://rhemvi.github.io/hcr-docs/) · [Nightly builds](https://github.com/rhemvi/hcr/releases/tag/nightly)

![HCR dashboard showing local projects and services running on a remote machine](.github/dashboard.png)

## Install HCR

Download the [latest release](https://github.com/rhemvi/hcr/releases/latest) for Linux or macOS. Extract `hcr` into a directory on your `PATH`.

Run `hcr` to open the dashboard. On first launch, HCR offers to set up [Herdr Core](https://github.com/herdrdev/herdr-core), which keeps your background tasks running.

## Start a task

HCR includes the [Task](https://taskfile.dev/) engine, so most existing Taskfiles work unchanged. Run `hcr --list` in your project directory to find a task. The examples below use `build` and `server`.

### In the foreground

For builds and tests, run the task in your current terminal.

```sh
hcr build
```

Just like `task build`, this prints output as the build runs and returns you to the prompt when it finishes. Foreground tasks work without Herdr Core.

### In the background

For a development server, add `--detach` to get your prompt back while the server runs.

```sh
hcr server --detach
```

You can now run tests in the same terminal or close it and come back later.

## Manage tasks from the command line

| Command | Action |
| --- | --- |
| `hcr ls` | List active tasks across projects and machines |
| `hcr logs server -f` | Follow the server logs |
| `hcr attach server` | Attach to the server’s terminal |
| `hcr restart server` | Restart the server |
| `hcr kill server` | Stop the server |
| `hcr down` | Stop all tasks in the current project |

Press `Ctrl+C` to stop following logs or `Ctrl+]` to leave an attached terminal. The server keeps running.

## Manage tasks in the dashboard

Open `hcr` from any directory to see background tasks grouped by project and machine. Select a task with the arrow keys.

| Key | Action |
| --- | --- |
| `Enter` | Follow the task’s logs |
| `a` | Attach to the live terminal |
| `Ctrl+]` | Return to the dashboard without stopping the task |
| `s` | Start or stop the task |
| `R` | Restart the task |
| `q` | Quit the dashboard and leave tasks running |

You can also start a task directly from the dashboard. Open `hcr` in your project directory, select an idle task and press `s`. It runs in the background just like a task started with `--detach`.

## Run a task remotely

With HCR installed on both machines, use `hc machine ls` to find a connected machine. This example starts `server` in `/srv/api` on `mini`.

```sh
hcr --on mini -d /srv/api server --detach
```

HCR uses the remote project’s Taskfile and environment. The service appears alongside your local tasks in the same dashboard.

## Wait for a service to be ready

HCR adds `ready` checks to Taskfiles so a task can start as soon as a service is ready. For example, a migration can run while PostgreSQL stays up.

```yaml
version: '3'

tasks:
  database:
    cmds:
      - postgres -D ./data
    ready:
      tcp: '127.0.0.1:5432'

  migrate:
    deps: [database]
    cmds:
      - go run ./cmd/migrate
```

With a PostgreSQL data directory initialized in `./data`, run `hcr migrate --detach`. HCR starts PostgreSQL, waits for the TCP port to open, then runs the migration. The database keeps running after the migration finishes.

See the [full documentation](https://rhemvi.github.io/hcr-docs/) for remote setup, service readiness checks and the command reference.

---

HCR is under development. Commands may change before v1.

[MIT License](LICENSE)
