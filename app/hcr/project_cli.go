package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
	"github.com/spf13/pflag"
)

const discoverProtocol = runner.DiscoverProtocol

const projectUsage = `usage: hcr project add --on NAME [PATH]
       hcr project list|ls [--on NAME]
       hcr project remove --on NAME [PATH]`

const projectHelp = projectUsage + `

Add defaults to the remote Core's home directory. To remove one of several
projects, specify the absolute path from the list. Use the machine ID to
remove a registration after its machine has been forgotten.`

func projectCLI(ctx context.Context, argv []string, connect func() (core.Client, error), out io.Writer) error {
	flags := pflag.NewFlagSet("project", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	help := flags.BoolP("help", "h", false, "Show usage")
	var name string
	flags.Func("on", "Core machine", func(value string) error {
		if name != "" || strings.TrimSpace(value) == "" || strings.HasPrefix(value, "-") {
			return errors.New("specify one machine name")
		}
		name = value
		return nil
	})
	if err := flags.Parse(argv); err != nil {
		return err
	}
	if *help {
		_, err := fmt.Fprintln(out, projectHelp)
		return err
	}
	action, path := flags.Arg(0), flags.Arg(1)
	if pos := flags.ArgsLenAtDash(); pos >= 0 && (pos != 1 || flags.NArg() != 2) {
		return errors.New(projectUsage)
	}
	switch action {
	case "add", "remove":
		if name == "" || flags.NArg() > 2 || flags.NArg() == 2 && path == "" {
			return errors.New(projectUsage)
		}
	case "list", "ls":
		if flags.NArg() != 1 {
			return errors.New(projectUsage)
		}
	default:
		return errors.New(projectUsage)
	}
	client, err := connect()
	if err != nil {
		return err
	}
	registry := runner.Registry{Client: client}
	switch action {
	case "add":
		p, err := registry.Add(ctx, name, path)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "Registered %s on %s\n", p.Root, p.Machine)
		return err
	case "remove":
		p, err := registry.Remove(ctx, name, path)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "Removed %s on %s\n", p.Root, p.Machine)
		return err
	}
	projects, err := registry.List(ctx, name)
	if err != nil {
		return err
	}
	if len(projects) == 0 {
		_, err := fmt.Fprintln(out, "No registered projects.")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "MACHINE\tMACHINE ID\tPATH")
	for _, p := range projects {
		fmt.Fprintf(w, "%s\t%s\t%s\n", p.Machine, p.MachineID, p.Root)
	}
	return w.Flush()
}

// Only inspect the directory supplied by machine.exec. Never open a registry or enumerate other machines.
func receiveDiscovery(ctx context.Context, argv []string, out io.Writer) error {
	if len(argv) != 0 {
		return errors.New("remote discovery takes no arguments")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	o, err := parse(nil, io.Discard)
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
	return json.NewEncoder(out).Encode(runner.Discovery{Root: p.Root, Tasks: p.Tasks})
}
