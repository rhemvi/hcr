package main

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
	"github.com/spf13/pflag"
)

func logsCLI(ctx context.Context, argv []string, connect func() (core.Client, error), out io.Writer) error {
	const usage = "usage: hcr logs TASK|[MACHINE/]ADDRESS [-d DIR] [--tail N] [--follow|-f]"
	flags := pflag.NewFlagSet("logs", pflag.ContinueOnError)
	flags.SetOutput(out)
	dir := flags.StringP("dir", "d", "", "Resolve task names in `DIR`. Addresses are not restricted to this project.")
	tail := flags.Int("tail", 0, "Show the last N lines across all commands (default: all retained lines)")
	follow := flags.BoolP("follow", "f", false, "Follow this run until it ends")
	help, yes := commonFlags(flags)
	if err := flags.Parse(argv); err != nil {
		return err
	}
	if *help {
		return printHelp(out, usage+"\n\nRead retained output. Use --tail 0 -f for new output only.", flags)
	}
	if flags.NArg() != 1 || strings.TrimSpace(flags.Arg(0)) == "" {
		return errors.New(usage)
	}
	if *tail < 0 {
		return errors.New("--tail must be non-negative")
	}
	if !flags.Changed("tail") {
		*tail = -1
	}
	o, err := parse([]string{"--dir=" + *dir}, io.Discard)
	if err != nil {
		return err
	}
	p, err := project.Current(o.inv)
	if err != nil {
		return err
	}
	if err := p.Discover(); err != nil {
		return err
	}
	client, err := connectCore(ctx, connect, *yes)
	if err != nil {
		return err
	}
	return runner.New(p, client, "").Logs(ctx, flags.Arg(0), *tail, *follow, out)
}
