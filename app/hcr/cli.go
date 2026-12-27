package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/go-task/task/v3"
	"github.com/go-task/task/v3/args"
	taskcli "github.com/go-task/task/v3/cli"
	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
	"github.com/spf13/pflag"
	"mvdan.cc/sh/v3/interp"
)

var (
	version = "dev"
	commit  string
	date    string
)

const usage = `Usage: hcr [flags] [task ...] [VAR=value ...] [-- args ...]

  hcr                     Open the dashboard in any directory
  hcr TASK                Run in this terminal without Herdr Core
  hcr TASK --detach       Submit to Herdr Core, including readiness checks
  hcr run TASK            Run a task named like an HCR command
  hcr ls [--json]         Show active tasks and machine availability
  hcr logs TASK|ADDRESS [--tail N] [-f]
                          Print retained output or follow a run
  hcr doctor [--on HOST]  Check the Taskfile, Core and remote HCR
  hcr project add --on HOST [DIR]
                          Register a project from a remote machine
  hcr project ls [--on HOST]
                          List registered remote projects
  hcr project remove --on HOST [DIR]
                          Forget a remote project without stopping its tasks
  hcr attach TASK|ADDRESS Attach interactively; Ctrl+] detaches
  hcr kill TASK|ADDRESS   Stop an owned task
  hcr restart TASK|ADDRESS
                          Restart a local task or a selected remote task
  hcr down                Stop this project, including pending startup
  hcr kill-all [--clean]  Confirm shutdown across local HCR projects, optionally clear history
  hcr clean-history [TASK | --all]
                          Remove finished history for a task, this project or all local projects

Remote tasks:
  hcr --on HOST [-d DIR] TASK --detach   Submit on a connected machine
  hcr restart --on HOST [-d DIR] TASK    Restart on that machine

Flags:
`

type options struct {
	on      string
	forward []string
	inv     taskcli.Invocation
	detach  bool
	all     bool
	clean   bool
	flags   *pflag.FlagSet
}

func parse(argv []string, out io.Writer) (options, error) {
	var o options
	var flags *pflag.FlagSet
	var err error
	o.inv, err = taskcli.Parse(argv, taskcli.Options{
		ProgramName: "hcr", Stdout: out,
		AddFlags: func(fs *pflag.FlagSet) {
			flags = fs
			fs.Func("on", "Run a managed task or restart on a connected Core `machine`", func(name string) error {
				if o.on != "" || strings.TrimSpace(name) == "" || strings.HasPrefix(name, "-") {
					return errors.New("specify one machine name")
				}
				o.on = name
				return nil
			})
			fs.BoolVar(&o.detach, "detach", false, "Return after submitting the orchestration to Core")
			fs.BoolVar(&o.all, "all", false, "Clean finished history across all projects (clean-history only)")
			fs.BoolVar(&o.clean, "clean", false, "Clear finished history after shutdown (kill-all only)")
		},
	})
	o.flags = flags
	if err == nil && o.on != "" {
		o.forward, err = remoteArgs(argv, flags)
	}
	if err == nil && o.inv.Help {
		flags.Lookup("version").Usage = "Show HCR version and build information."
	}
	return o, err
}

func runCLI(ctx context.Context, argv []string, connect func() (core.Client, error), binary string) error {
	if len(argv) > 0 {
		switch argv[0] {
		case runner.RemoteProtocol:
			return receiveRemote(ctx, argv[1:], binary)
		case discoverProtocol:
			return receiveDiscovery(ctx, argv[1:], os.Stdout)
		case doctorProtocol:
			return receiveDoctor(ctx, argv[1:], os.Stdout)
		case "doctor":
			return doctorCLI(ctx, argv[1:], connect, os.Stdout)
		case "project":
			return projectCLI(ctx, argv[1:], connect, os.Stdout)
		}
		command, args := scopedCommand(argv)
		switch command {
		case "logs":
			return logsCLI(ctx, args, connect, os.Stdout)
		case "ls":
			return listCLI(ctx, args, connect, os.Stdout, os.Stderr)
		}
	}
	o, err := parse(argv, os.Stdout)
	if err != nil {
		return err
	}
	if o.on != "" {
		return o.submitRemote(ctx, connect, os.Stdout)
	}
	if o.inv.Version {
		fmt.Println("hcr", version)
		if commit != "" {
			fmt.Println("commit:", commit)
			fmt.Println("built:", date)
		}
		return nil
	}
	p, err := project.Current(o.inv)
	if err != nil {
		return err
	}
	in := &p.Invocation
	explicit := len(in.Args) > 0 && in.Args[0] == "run" && (!in.IsInspection() || in.Summary || in.Dry)
	if explicit {
		in.Args = in.Args[1:]
		if len(in.Args) == 0 {
			return errors.New("usage: hcr run TASK")
		}
	}
	if in.IsInspection() {
		return runLocal(ctx, in, explicit)
	}
	if len(in.Args) == 0 && o.detach {
		return errors.New("usage: hcr TASK --detach")
	}
	action := ""
	if !explicit && !in.Status {
		action = actionName(in.Args)
	}
	if o.all && action != "clean-history" {
		return errors.New("--all is only valid with clean-history")
	}
	if o.clean && action != "kill-all" {
		return errors.New("--clean is only valid with kill-all")
	}
	if action != "" {
		if err := o.validateLifecycle(action); err != nil {
			return err
		}
	}
	openDashboard := len(in.Args) == 0 && !in.Status && !in.Watch
	if !o.detach && !openDashboard && action == "" {
		return runLocal(ctx, in, explicit)
	}
	client, err := connect()
	if err != nil {
		return err
	}
	if action == "" || action == "restart" {
		if err := p.ReadStdin(os.Stdin); err != nil {
			return err
		}
	}
	if openDashboard || action == "restart" {
		if err := p.Discover(); err != nil {
			return err
		}
	}
	service := runner.New(p, client, binary)
	if action != "" {
		return lifecycle(ctx, service, o, os.Stdin, os.Stdout)
	}
	if openDashboard {
		model := newDashboard(service, client.Socket)
		defer model.cancel()
		_, err := tea.NewProgram(model, tea.WithContext(ctx)).Run()
		return err
	}
	t, err := service.Launch(ctx, in.Args)
	if err != nil {
		return err
	}
	fmt.Printf("Submitted orchestration %s (%s)\n", t.Name, t.Address)
	return nil
}

func historyMessage(cleaned bool) string {
	if cleaned {
		return "Finished history cleared."
	}
	return "No finished history to clear."
}

func runLocal(ctx context.Context, in *taskcli.Invocation, explicit bool) error {
	err := in.Run(ctx, taskcli.Options{ProgramName: "hcr", Usage: usage, SafeInspection: true})
	if err == nil {
		return nil
	}
	if ready, ok := errors.AsType[*task.ReadinessRequiresEngineError](err); ok {
		names := make([]string, 0, len(in.Args))
		for _, arg := range in.Args {
			if !strings.Contains(arg, "=") {
				names = append(names, arg)
			}
		}
		if len(names) == 0 {
			names = append(names, "default")
		}
		targets, err := args.ToQuotedString(names)
		if err != nil {
			return err
		}
		if explicit {
			targets = "run " + targets
		}
		return fmt.Errorf("task: %q declares ready and requires managed execution. Run `hcr %s --detach` or start it from the dashboard", ready.Task, targets)
	}
	return interp.ExitStatus(in.Report(err))
}
