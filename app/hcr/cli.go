package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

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
  hcr connect             Serve read-only task snapshots over standard input and output
  hcr ls                  Show active tasks on this and connected machines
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
	if err == nil && o.on != "" {
		o.forward, err = remoteArgs(argv, flags)
	}
	if err == nil && o.inv.Help {
		flags.Lookup("version").Usage = "Show HCR version and build information."
	}
	return o, err
}

func runCLI(ctx context.Context, argv []string, connect func() (core.Client, error), binary string) error {
	if len(argv) > 0 && argv[0] == runner.RemoteProtocol {
		return receiveRemote(ctx, argv[1:], binary)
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
	switch action {
	case "connect":
		if len(argv) != 1 {
			return errors.New("usage: hcr connect")
		}
		client, err := connect()
		if err != nil {
			return err
		}
		return serveTasks(ctx, client, os.Stdin, os.Stdout)
	case "clean-history":
		invalidScope := len(in.Args) > 2 || len(in.Args) == 2 && (o.all || in.Args[1] == "")
		if invalidScope || o.detach || in.Watch || len(in.Extra) != 0 {
			return errors.New("usage: hcr clean-history [TASK | --all]")
		}
	case "kill-all":
		if len(in.Args) != 1 || o.detach || in.Watch || len(in.Extra) != 0 {
			return errors.New("usage: hcr kill-all [--clean]")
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

func lifecycle(ctx context.Context, s *runner.Service, o options, input *os.File, out io.Writer) error {
	args := o.inv.Args
	action := args[0]
	switch action {
	case "clean-history":
		scope := runner.HistoryScope{Root: s.Root(), All: o.all}
		if len(args) == 2 {
			scope.Task = args[1]
		}
		cleaned, err := s.CleanHistory(ctx, scope)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, historyMessage(cleaned))
		return nil
	case "ls", "down":
		if len(args) != 1 {
			return fmt.Errorf("usage: hcr %s", action)
		}
	case "attach", "kill", "restart":
		if len(args) != 2 {
			return fmt.Errorf("usage: hcr %s TASK", action)
		}
	}
	switch action {
	case "ls":
		rows, err := s.List(ctx)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "PROJECT\tTASK\tTERMINAL\tSTATE")
		for _, row := range rows {
			if row.Live || row.Pending {
				fmt.Fprintf(w, "%q\t%q\t%s\t%s\n", row.Root, row.ID, row.ControlAddress(), row.Status)
			}
		}
		return w.Flush()
	case "down":
		return s.Down(ctx)
	case "kill-all":
		plan, err := s.Plan(ctx, true)
		if err != nil {
			return err
		}
		if plan.Empty() {
			fmt.Fprintln(out, "Nothing to stop.")
			if !o.clean {
				return nil
			}
		}
		plan.Preview(out)
		switch {
		case plan.Empty():
			fmt.Fprint(out, "Clear finished HCR history and logs across all local projects? [y/N] ")
		case o.clean:
			fmt.Fprint(out, "Stop these HCR runs and clear history and logs across all local projects? [y/N] ")
		default:
			fmt.Fprint(out, "Stop these HCR runs across all local projects? [y/N] ")
		}
		answer := bufio.NewScanner(input)
		if !answer.Scan() {
			return answer.Err()
		}
		switch strings.ToLower(strings.TrimSpace(answer.Text())) {
		case "y", "yes":
			if !o.clean {
				return s.Shutdown(ctx, plan)
			}
			cleaned, err := s.ShutdownAndClean(ctx, plan)
			if err != nil {
				return err
			}
			fmt.Fprintln(out, historyMessage(cleaned))
			return nil
		default:
			fmt.Fprintln(out, "Cancelled.")
			return nil
		}
	}
	row, err := s.Find(ctx, args[1])
	if err != nil {
		return err
	}
	switch action {
	case "attach":
		return s.Attach(ctx, row, input, out)
	case "restart":
		return s.Restart(ctx, row)
	default:
		return s.Stop(ctx, row)
	}
}
