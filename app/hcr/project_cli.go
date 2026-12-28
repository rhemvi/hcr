package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
	"github.com/spf13/pflag"
)

const discoverProtocol = runner.DiscoverProtocol

const projectUsage = `usage: hcr project add --on HOST [DIR]
       hcr project ls [--on HOST]
       hcr project remove --on HOST [DIR]`

const projectHelp = projectUsage + `

  add       Register DIR (default: remote home).
  ls        List registered paths (alias: list).
  remove    Unregister without stopping tasks.

If HOST has several projects, remove requires the
absolute path shown by hcr project ls.
For a forgotten machine, use its ID as HOST.

Register a project, then run a task there:
  hcr project add --on mini /srv/api
  hcr --on mini -d /srv/api serve --detach`

func projectCLI(ctx context.Context, argv []string, connect func() (core.Client, error), out io.Writer) error {
	flags := pflag.NewFlagSet("project", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	help, yes := commonFlags(flags)
	var name string
	machineFlag(flags, &name)
	if err := flags.Parse(argv); err != nil {
		return err
	}
	action, path := flags.Arg(0), flags.Arg(1)
	if *help {
		text := projectHelp
		switch action {
		case "add":
			text = "usage: hcr project add --on HOST [DIR]\n\nRegister a remote project. DIR defaults to the remote home directory."
		case "ls", "list":
			text = "usage: hcr project ls [--on HOST]\n\nList registered remote project paths and machine IDs."
		case "remove":
			text = "usage: hcr project remove --on HOST [DIR]\n\nUnregister without stopping tasks. For multiple projects, use the absolute path from hcr project ls."
		}
		return printHelp(out, text, flags)
	}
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
	client, err := connectCore(ctx, connect, *yes)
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
