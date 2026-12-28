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

type options struct {
	operation *runner.Maintenance
	on        string
	forward   []string
	inv       taskcli.Invocation
	detach    bool
	all       bool
	clean     bool
	flags     *pflag.FlagSet
}

func parse(argv []string, out io.Writer) (options, error) {
	var o options
	var flags *pflag.FlagSet
	var err error
	o.inv, err = taskcli.Parse(argv, taskcli.Options{
		ProgramName: "hcr", Stdout: out,
		AddFlags: func(fs *pflag.FlagSet) {
			flags = fs
			machineFlag(fs, &o.on)
			fs.BoolVar(&o.detach, "detach", false, "Return after submitting the orchestration to Core")
			fs.BoolVar(&o.all, "all", false, "Clean finished history across all projects (clean-history only)")
			fs.BoolVar(&o.clean, "clean", false, "Clear finished history after shutdown (kill-all only)")
		},
	})
	o.flags = flags
	if err != nil {
		return o, err
	}
	if o.inv.Status && o.detach {
		return o, project.ErrDetachedStatus
	}
	if o.on != "" && !o.inv.Help {
		o.operation, err = o.maintenance(flags)
		if err != nil || o.operation != nil {
			return o, err
		}
	}
	if err == nil && o.on != "" {
		o.forward, err = remoteArgs(argv, flags)
	}
	return o, err
}

func machineFlag(flags *pflag.FlagSet, on *string) {
	flags.Func("on", "Select Core machine `HOST` by name.", func(name string) error {
		if *on != "" || strings.TrimSpace(name) == "" || strings.HasPrefix(name, "-") {
			return errors.New("specify one machine name")
		}
		*on = name
		return nil
	})
}

// Task configuration must not authorize HCR actions.
func (o options) yes() bool {
	return o.flags.Changed("yes") && o.inv.AssumeYes
}

func scopedName(name string) bool {
	switch name {
	case "logs", "ls", "doctor", "project":
		return true
	}
	return false
}

// Find the first positional argument without interpreting flags after the command.
func scopedCommand(argv []string) (string, []string) {
	i := 0
	if strings.HasPrefix(argv[0], "-") {
		prefix := pflag.NewFlagSet("hcr", pflag.ContinueOnError)
		prefix.SetOutput(io.Discard)
		prefix.SetInterspersed(false)
		prefix.BoolP("help", "h", false, "")
		prefix.BoolP("yes", "y", false, "")
		prefix.StringP("dir", "d", "", "")
		prefix.String("on", "", "")
		prefix.BoolP("json", "j", false, "")
		prefix.BoolP("follow", "f", false, "")
		prefix.Int("tail", 0, "")
		if err := prefix.Parse(argv); err != nil || prefix.ArgsLenAtDash() >= 0 || prefix.NArg() == 0 {
			return "", nil
		}
		i = len(argv) - prefix.NArg()
	}
	if !scopedName(argv[i]) {
		return "", nil
	}
	if i == 0 {
		return argv[i], argv[1:]
	}
	return argv[i], append(argv[:i:i], argv[i+1:]...)
}

func runCLI(ctx context.Context, argv []string, connect func() (core.Client, error), binary string) error {
	if len(argv) > 0 {
		switch argv[0] {
		case runner.MaintenanceProtocol:
			return receiveMaintenance(ctx, argv[1:])
		case runner.RemoteProtocol:
			return receiveRemote(ctx, argv[1:], binary)
		case discoverProtocol:
			return receiveDiscovery(ctx, argv[1:], os.Stdout)
		case doctorProtocol:
			return receiveDoctor(ctx, argv[1:], os.Stdout)
		}
		command, args := scopedCommand(argv)
		switch command {
		case "doctor":
			return doctorCLI(ctx, args, connect, os.Stdout)
		case "project":
			return projectCLI(ctx, args, connect, os.Stdout)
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
	if len(argv) > 0 && argv[0] == "__complete" {
		p, err := project.Current(o.inv)
		if err != nil {
			return err
		}
		return runLocal(ctx, &p.Invocation, false)
	}
	if o.inv.Version {
		fmt.Println("hcr", version)
		if commit != "" {
			fmt.Println("commit:", commit)
			fmt.Println("built:", date)
		}
		return nil
	}
	args := o.inv.Args
	explicit := len(args) > 0 && args[0] == "run"
	action := actionName(args)
	if o.inv.Help {
		return o.printUsage(os.Stdout, action, explicit)
	}
	if scopedName(action) {
		return fmt.Errorf("unsupported flags for hcr %s; see hcr %s --help or use hcr run %s for a Taskfile task", action, action, action)
	}
	if o.flags.Changed("all") && action != "clean-history" {
		return errors.New("--all is only valid with clean-history")
	}
	if o.flags.Changed("clean") && action != "kill-all" {
		return errors.New("--clean is only valid with kill-all")
	}
	if o.on != "" {
		if o.operation != nil {
			return o.runMaintenance(ctx, connect, os.Stdin, os.Stdout)
		}
		return o.submitRemote(ctx, connect, os.Stdout)
	}
	if action != "" {
		if err := o.validateLifecycle(action); err != nil {
			return err
		}
	}
	p, err := project.Current(o.inv)
	if err != nil {
		return err
	}
	p.AssumeYesSet = o.flags.Changed("yes")
	in := &p.Invocation
	if explicit {
		in.Args = in.Args[1:]
		if len(in.Args) == 0 {
			return errors.New("usage: hcr run TASK")
		}
	}
	if in.IsInspection() {
		if o.detach {
			return errors.New("--detach requires a task run, not Taskfile inspection or setup")
		}
		return runLocal(ctx, in, explicit)
	}
	if len(in.Args) == 0 && o.detach {
		return errors.New("usage: hcr TASK --detach")
	}
	openDashboard := len(in.Args) == 0 && !in.Status && !in.Watch
	if !o.detach && !openDashboard && action == "" {
		return runLocal(ctx, in, explicit)
	}
	client, err := connectCore(ctx, connect, o.yes())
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
	printWatchNotice(t)
	fmt.Printf("Submitted orchestration %s (%s)\n", t.Name, t.Address)
	return nil
}

func watchNotice(receipt runner.Submission) string {
	if receipt.WatchIgnored {
		return "Watch ignored. Running once. Use --watch in the foreground."
	}
	return ""
}

func printWatchNotice(receipt runner.Submission) {
	if message := watchNotice(receipt); message != "" {
		fmt.Fprintln(os.Stderr, message)
	}
}

func historyMessage(cleaned bool) string {
	if cleaned {
		return "Finished history cleared."
	}
	return "No finished history to clear."
}

func runLocal(ctx context.Context, in *taskcli.Invocation, explicit bool) error {
	err := in.Run(ctx, taskcli.Options{ProgramName: "hcr", SafeInspection: true})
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
