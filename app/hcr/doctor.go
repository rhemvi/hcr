package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	taskcli "github.com/go-task/task/v3/cli"
	taskerrors "github.com/go-task/task/v3/errors"
	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"
)

const doctorProtocol = runner.DoctorProtocol

func receiveDoctor(ctx context.Context, argv []string, out io.Writer) error {
	if len(argv) != 0 {
		return errors.New("invalid remote doctor request")
	}
	client, err := coreClient()
	if err != nil {
		return err
	}
	id, err := client.Identity(ctx)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(runner.DoctorReply{Version: version, Protocol: runner.RemoteProtocol, CoreID: id})
}

func doctorCLI(ctx context.Context, argv []string, connect func() (core.Client, error), out io.Writer) error {
	const usage = "usage: hcr doctor [--on HOST]"
	flags := pflag.NewFlagSet("doctor", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	help := flags.BoolP("help", "h", false, "Show this help")
	var on string
	machineFlag(flags, &on)
	if err := flags.Parse(argv); err != nil {
		return fmt.Errorf("%s: %w", usage, err)
	}
	if *help {
		return printHelp(out, usage+"\n\nCheck the local Taskfile, Core connection and remote HCR compatibility.", flags)
	}
	if flags.NArg() != 0 || flags.ArgsLenAtDash() >= 0 {
		return errors.New(usage)
	}

	fmt.Fprintf(out, "HCR: %s (protocol %s)\n", version, runner.RemoteProtocol)
	file, fileErr := doctorTaskfile()
	if fileErr != nil {
		fmt.Fprintf(out, "Taskfile: invalid; check the project configuration: %v\n", fileErr)
	} else if file == "" {
		fmt.Fprintln(out, "Taskfile: not found in this directory (optional)")
	} else {
		fmt.Fprintf(out, "Taskfile: valid (%s)\n", file)
	}

	client, err := connect()
	if client.Socket != "" {
		fmt.Fprintf(out, "Core socket: %s\n", client.Socket)
	}
	if err == nil {
		_, err = client.Identity(ctx)
	}
	if err != nil {
		return fmt.Errorf("cannot reach Herdr Core; check HC_SOCKET or run 'hc server start': %w", err)
	}
	fmt.Fprintln(out, "Herdr Core: connected")
	machines, err := client.Machines(ctx)
	if err != nil {
		return fmt.Errorf("cannot list Core machines; check 'hc machine ls': %w", err)
	}
	if err := doctorMachines(ctx, client, machines, on, out); err != nil {
		return err
	}
	if fileErr != nil {
		return errors.New("local Taskfile validation failed")
	}
	return nil
}

func doctorTaskfile() (string, error) {
	opts := taskcli.Options{Stdout: io.Discard, Stderr: io.Discard, Stdin: strings.NewReader("")}
	in, err := taskcli.Parse(nil, opts)
	if err != nil {
		return "", err
	}
	p, err := project.Current(in)
	if err != nil {
		return "", err
	}
	e := p.Invocation.Executor(opts)
	e.Dry = true
	if err := e.Setup(); err != nil {
		if missing, ok := errors.AsType[taskerrors.TaskfileNotFoundError](err); ok && missing.AskInit && !missing.OwnerChange {
			return "", nil
		}
		return "", err
	}
	return e.Entrypoint, nil
}

func doctorMachines(ctx context.Context, client core.Client, machines []core.Machine, on string, out io.Writer) error {
	if on != "" {
		i := slices.IndexFunc(machines, func(m core.Machine) bool { return m.Name == on })
		if i < 0 {
			return fmt.Errorf("unknown Core machine %q; check 'hc machine ls'", on)
		}
		machines = machines[i : i+1]
	}
	if len(machines) == 0 {
		fmt.Fprintln(out, "Machines: none registered")
		return nil
	}
	fmt.Fprintln(out, "Machines:")
	results := make([]string, len(machines))
	var checks errgroup.Group
	checks.SetLimit(4)
	for i, machine := range machines {
		checks.Go(func() error {
			remote, err := runner.CheckMachine(ctx, client, machine)
			if err != nil {
				results[i] = fmt.Sprintf("failed: %v", err)
				return err
			}
			results[i] = fmt.Sprintf("HCR %s compatible, Core connected", remote)
			return nil
		})
	}
	err := checks.Wait()
	for i, machine := range machines {
		fmt.Fprintf(out, "  %s: %s; %s\n", machine.Name, machine.State, results[i])
	}
	if err != nil {
		return errors.New("remote diagnostics failed")
	}
	return nil
}
