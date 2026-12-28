package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/pflag"
	"golang.org/x/term"
)

const usage = `Usage: hcr [flags] [task ...] [VAR=value ...] [-- args ...]
       hcr COMMAND [options]

Dashboard:
  hcr                                      Open the dashboard

Run tasks:
  hcr TASK                                 Run here without Herdr Core
  hcr run TASK                             Explicitly run a Taskfile task
  hcr TASK --detach                        Submit to Core with readiness checks
  hcr --on HOST [-d DIR] TASK --detach     Submit on a remote machine

Inspect:
  hcr --list                               List Taskfile tasks with descriptions
  hcr --list-all                           List all public Taskfile tasks
  hcr ls [--json]                          List active runs and machine states
  hcr logs TASK|ADDRESS [--tail N] [-f]    Print or follow retained output
  hcr attach TASK|ADDRESS                  Attach; Ctrl+] detaches
  hcr doctor [--on HOST]                   Check the Taskfile, Core and HCR

Control:
  hcr restart TASK|ADDRESS                 Restart one local or remote task
  hcr restart --on HOST [-d DIR] TASK      Restart a remote task by name
  hcr kill TASK|ADDRESS                    Stop one HCR task
  hcr down                                 Stop this project, including startup
  hcr kill-all                             Stop runs in all local projects

History:
  hcr clean-history [TASK]                 Clear finished logs and results here
  hcr clean-history --all                  Clear them across all local projects
  hcr kill-all --clean                     Stop all local runs and clear history

Remote cleanup:
  hcr down --on HOST -d DIR                Stop a remote project
  hcr clean-history --on HOST -d DIR [TASK]
  hcr clean-history --on HOST --all        Clear all remote history
  hcr kill-all --on HOST [--clean]         Preview and confirm on HOST

Remote projects:
  hcr project add --on HOST [DIR]          Register a remote project
  hcr project ls [--on HOST]               List registered projects
  hcr project remove --on HOST [DIR]       Unregister without stopping tasks

Use hcr COMMAND --help for command flags. Use hcr run down for a task named down.
Local project-wide cleanup and kill-all require confirmation or --yes.`

const runHelp = `usage: hcr run [flags] TASK ... [VAR=value ...] [-- args ...]
       hcr [flags] TASK ... [VAR=value ...] [-- args ...]

Run Taskfile tasks in the foreground or use --detach for managed execution.
Use run to select a task named like an HCR command, e.g. hcr run down --dry.
Remote example: hcr --on mini -d /srv/api run serve --detach`

var lifecycleHelp = map[string]string{
	"attach": `usage: hcr attach TASK|[HOST/]ADDRESS

Attach to a live task. Press Ctrl+] to detach without stopping it.`,
	"kill": `usage: hcr kill TASK|[HOST/]ADDRESS

Stop one HCR task immediately. Use hcr ls to find its terminal address.`,
	"restart": `usage: hcr restart TASK|[HOST/]ADDRESS
       hcr restart --on HOST [-d DIR] TASK

Restart one task with current defaults, not its original arguments.`,
	"down": `usage: hcr down [-d DIR]
       hcr down --on HOST -d DIR

Stop the selected project's runs and cancel pending startup without prompting.
Finished history is kept. Use hcr kill-all for all local projects.`,
	"kill-all": `usage: hcr kill-all [--clean] [-y]
       hcr kill-all --on HOST [--clean]

Preview and stop HCR runs across all local projects. History is kept unless
--clean is set. One confirmation covers both actions, even if only cleanup
remains. Remote shutdown always asks for confirmation. Use --yes locally.`,
	"clean-history": `usage: hcr clean-history [-d DIR] [TASK] [-y]
       hcr clean-history --all [-y]
       hcr clean-history --on HOST -d DIR [TASK]
       hcr clean-history --on HOST --all

Clear finished results and logs, not running tasks or Task's fingerprint cache.
A single task is cleared immediately. The current project or all local projects
require confirmation. Remote cleanup acts immediately. Use --yes locally.`,
}

const startCoreHelp = "Start an installed Core if needed. Never approves installation."

func commonFlags(flags *pflag.FlagSet) (help, yes *bool) {
	return flags.BoolP("help", "h", false, "Show this help."),
		flags.BoolP("yes", "y", false, startCoreHelp)
}

func (o options) printUsage(out io.Writer, action string, explicit bool) error {
	o.flags.Lookup("help").Usage = "Show HCR or command help."
	o.flags.Lookup("watch").Usage = "Watch tasks in the foreground. Managed tasks run once."
	o.flags.Lookup("version").Usage = "Show HCR version and build information."
	o.flags.Lookup("dir").Usage = "Select project `DIR` (remote with --on)."
	yes := o.flags.Lookup("yes")
	yes.Usage = "Approve Task prompts, CLI confirmations and Core startup, not installation."
	yes.DefValue = "false"
	if text := lifecycleHelp[action]; text != "" {
		o.flags.Lookup("help").Usage = "Show command help."
		dir := o.flags.Lookup("dir")
		switch action {
		case "kill-all":
			o.flags.Lookup("clean").Usage = "Clear finished history and logs after shutdown."
			yes.Usage = "Skip confirmation and start installed Core locally only."
		case "clean-history":
			o.flags.Lookup("all").Usage = "Clear finished history and logs across all local projects."
			dir.Usage = "Select project `DIR`. Cannot be used with --all."
			yes.Usage = "Skip confirmation and start installed Core locally only."
		case "attach", "kill":
			dir.Usage = "Resolve task names in `DIR`. Addresses are not restricted to this project."
			yes.Usage = startCoreHelp
		case "down":
			dir.Usage = "Stop the selected project in `DIR`."
			yes.Usage = startCoreHelp
		case "restart":
			o.flags.Lookup("color").Usage = "Set Task output color for the new run."
		}
		flags := pflag.NewFlagSet(action, pflag.ContinueOnError)
		o.flags.VisitAll(func(f *pflag.Flag) {
			if o.lifecycleFlag(action, f.Name) || f.Name == "on" && (action == "down" || action == "kill-all" || action == "clean-history") {
				flags.AddFlag(f)
			}
		})
		return printHelp(out, text, flags)
	}
	text := usage
	if explicit {
		text = runHelp
	}
	common := pflag.NewFlagSet("Common", pflag.ContinueOnError)
	hcr := pflag.NewFlagSet("HCR", pflag.ContinueOnError)
	task := pflag.NewFlagSet("Task", pflag.ContinueOnError)
	o.flags.VisitAll(func(f *pflag.Flag) {
		switch f.Name {
		case "help", "yes", "dir", "version":
			common.AddFlag(f)
		case "detach", "on":
			hcr.AddFlag(f)
		case "clean", "all":
			if !explicit {
				hcr.AddFlag(f)
			}
		default:
			task.AddFlag(f)
		}
	})
	return printHelp(out, text, common, hcr, task)
}

type helpValue struct{ pflag.Value }

// Hide IsBoolFlag from pflag's formatter so it aligns columns without [=true|false].
func flagHelp(flags *pflag.FlagSet, width int) string {
	var display pflag.FlagSet
	display.SortFlags = flags.SortFlags
	flags.VisitAll(func(f *pflag.Flag) {
		if f.Value.Type() == "bool" {
			flag := *f
			flag.Value = helpValue{f.Value}
			display.AddFlag(&flag)
		} else {
			display.AddFlag(f)
		}
	})
	return display.FlagUsagesWrapped(width)
}

func printHelp(out io.Writer, text string, groups ...*pflag.FlagSet) error {
	width := 80
	if file, ok := out.(*os.File); ok {
		if cols, _, err := term.GetSize(int(file.Fd())); err == nil && cols > 0 {
			width = cols
		}
	}
	for line := range strings.SplitSeq(text, "\n") {
		if len(line) > width {
			if command, description, ok := strings.Cut(strings.TrimSpace(line), "  "); ok {
				line = "  " + command + "\n" + strings.TrimSpace(description)
			}
			wrapped := ansi.Wrap(line, max(1, width-4), "")
			line = strings.ReplaceAll(wrapped, "\n", "\n    ")
		}
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	for _, flags := range groups {
		title := "Flags:"
		if len(groups) > 1 {
			title = flags.Name() + " flags:"
		}
		if _, err := fmt.Fprintf(out, "\n%s\n%s", title, flagHelp(flags, width)); err != nil {
			return err
		}
	}
	return nil
}
