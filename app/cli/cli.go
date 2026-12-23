package cli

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
	"github.com/rhemvi/hcr/app/dashboard"
	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
	"github.com/spf13/pflag"
	"mvdan.cc/sh/v3/interp"
)

const usage = `Usage: hcr [flags] [task ...] [VAR=value ...] [-- args ...]

  hcr                     Open the dashboard in any directory
  hcr TASK                Run in this terminal without Herdr Core
  hcr TASK --detach       Submit to Herdr Core, including readiness checks
  hcr run TASK            Run a task named like an HCR command
  hcr ls                  Show active tasks across local projects
  hcr attach TASK|ADDRESS Attach interactively; Ctrl+] detaches
  hcr kill TASK|ADDRESS   Stop an owned task
  hcr restart TASK        Restart a task in this project
  hcr down                Stop this project, including pending startup
  hcr kill-all            Confirm shutdown across all HCR projects

Flags:
`

type options struct {
	inv    taskcli.Invocation
	detach bool
}

func parse(argv []string, out io.Writer) (options, error) {
	var o options
	var err error
	o.inv, err = taskcli.Parse(argv, taskcli.Options{
		ProgramName: "hcr", Stdout: out,
		AddFlags: func(fs *pflag.FlagSet) {
			fs.BoolVar(&o.detach, "detach", false, "Return after submitting the orchestration to Core")
		},
	})
	return o, err
}

func Run(ctx context.Context, argv []string, connect func() (core.Client, error), binary string) error {
	o, err := parse(argv, os.Stdout)
	if err != nil {
		return err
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
	if !explicit && !in.Status && len(in.Args) > 0 {
		switch in.Args[0] {
		case "ls", "down", "kill-all", "attach", "kill", "restart":
			action = in.Args[0]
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
		return lifecycle(ctx, service, in.Args, os.Stdin, os.Stdout)
	}
	if openDashboard {
		_, err := tea.NewProgram(dashboard.New(service, client.Socket), tea.WithContext(ctx)).Run()
		return err
	}
	if !in.Status {
		opts := taskcli.Options{}
		if p.StdinTaskfile != nil {
			opts.Stdin = strings.NewReader(*p.StdinTaskfile)
		}
		if err := in.ValidateLocalTargets(ctx, opts); err != nil {
			return interp.ExitStatus(in.Report(err))
		}
	}
	t, err := service.Launch(ctx, in.Args)
	if err != nil {
		return err
	}
	fmt.Printf("Submitted orchestration %s (%s)\n", t.Name, t.Address)
	return nil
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

func lifecycle(ctx context.Context, s *runner.Service, args []string, input *os.File, out io.Writer) error {
	action := args[0]
	switch action {
	case "ls", "down", "kill-all":
		if len(args) != 1 {
			return fmt.Errorf("usage: hcr %s", action)
		}
	default:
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
				fmt.Fprintf(w, "%q\t%q\t%s\t%s\n", row.Root, row.ID, row.Address, row.Status)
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
			return nil
		}
		plan.Preview(out)
		fmt.Fprint(out, "Stop these HCR runs across all projects? [y/N] ")
		answer := bufio.NewScanner(input)
		if !answer.Scan() {
			return answer.Err()
		}
		switch strings.ToLower(strings.TrimSpace(answer.Text())) {
		case "y", "yes":
			return s.Shutdown(ctx, plan)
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
