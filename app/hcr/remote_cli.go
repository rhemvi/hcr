package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
	"github.com/spf13/pflag"
)

// Forward only explicit flags. Core selects the working directory and remote HCR loads its own defaults.
func remoteArgs(argv []string, flags *pflag.FlagSet) ([]string, error) {
	var forward []string
	err := flags.ParseAll(argv, func(f *pflag.Flag, value string) error {
		if f.Name != "on" && f.Name != "dir" {
			forward = append(forward, "--"+f.Name+"="+value)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	args := flags.Args()
	if pos := flags.ArgsLenAtDash(); pos >= 0 {
		forward = append(forward, args[:pos]...)
		forward = append(forward, "--")
		args = args[pos:]
	}
	return append(forward, args...), nil
}

func actionName(args []string) string {
	if len(args) > 0 {
		switch args[0] {
		case "connect", "ls", "down", "kill-all", "attach", "kill", "restart", "clean-history":
			return args[0]
		}
	}
	return ""
}

func (o options) validateRemote() error {
	in := o.inv
	if in.IsInspection() || in.Watch || in.Status || in.Global || in.Interactive || in.Entrypoint == "-" || o.clean || o.all {
		return errors.New("--on supports managed launches and restarts using a remote Taskfile")
	}
	switch action := actionName(in.Args); action {
	case "restart":
		if len(in.Args) != 2 || in.Args[1] == "" || len(in.Extra) > 0 || o.detach {
			return errors.New("usage: hcr restart --on MACHINE [-d DIR] TASK")
		}
		return nil
	case "":
	default:
		return fmt.Errorf("--on does not support %s", action)
	}
	args := in.Args
	if len(args) > 0 && args[0] == "run" {
		args = args[1:]
	}
	if len(args) == 0 || !o.detach {
		return errors.New("usage: hcr --on MACHINE [-d DIR] TASK --detach")
	}
	return nil
}

func (o options) submitRemote(ctx context.Context, connect func() (core.Client, error), out io.Writer) error {
	if err := o.validateRemote(); err != nil {
		return err
	}
	client, err := connect()
	if err != nil {
		return err
	}
	receipt, err := runner.SubmitRemote(ctx, client, o.on, o.inv.Dir, o.forward)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Submitted orchestration %s (%s)\n", receipt.Name, receipt.Address)
	return err
}

// machine.exec starts this process in the remote project, with that Core's environment.
func receiveRemote(ctx context.Context, args []string, binary string) error {
	if len(args) < 4 || args[0] == "" {
		return errors.New("invalid remote submission")
	}
	machine, address, run := args[0], args[1], args[2]
	o, err := parse(args[3:], io.Discard)
	if err != nil {
		return err
	}
	if o.on != "" || o.inv.Dir != "" {
		return errors.New("remote submission cannot be redirected")
	}
	if err := o.validateRemote(); err != nil {
		return err
	}
	client, err := coreClient()
	if err != nil {
		return err
	}
	id, err := client.Identity(ctx)
	if err != nil {
		return fmt.Errorf("check remote Core session: %w", err)
	}
	if id != machine {
		return errors.New("remote hcr resolved a different Core session")
	}
	p, err := project.Current(o.inv)
	if err != nil {
		return err
	}
	restart := actionName(o.inv.Args) == "restart"
	if restart {
		if err := p.Discover(); err != nil {
			return err
		}
	}
	service := runner.New(p, client, binary)
	var terminal core.Terminal
	if restart {
		terminal, err = service.RestartTask(ctx, o.inv.Args[1], address, run)
	} else {
		tasks := o.inv.Args
		if tasks[0] == "run" {
			tasks = tasks[1:]
		}
		terminal, err = service.Launch(ctx, tasks)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(runner.Submission{Name: terminal.Name, Address: terminal.Address})
}
