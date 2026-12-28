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

func listCLI(ctx context.Context, args []string, connect func() (core.Client, error), out, warnings io.Writer) error {
	const usage = "usage: hcr ls [--json]"
	flags := pflag.NewFlagSet("ls", pflag.ContinueOnError)
	flags.SetOutput(out)
	asJSON := flags.BoolP("json", "j", false, "Print active tasks and machine states as JSON")
	help, yes := commonFlags(flags)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *help {
		return printHelp(out, usage+"\n\nList active runs across all projects and machine states.\nUse hcr --list for Taskfile tasks.", flags)
	}
	if flags.NArg() != 0 {
		return errors.New(usage)
	}
	client, err := connectCore(ctx, connect, *yes)
	if err != nil {
		return err
	}
	return printList(ctx, runner.New(project.Project{}, client, ""), *asJSON, out, warnings)
}

type listedTask struct {
	Machine   string        `json:"machine"`
	Root      string        `json:"project"`
	Task      string        `json:"task"`
	Terminal  string        `json:"terminal"`
	State     runner.Status `json:"state"`
	CreatedMS uint64        `json:"created_ms,omitempty"`
}

type listing struct {
	Tasks    []listedTask           `json:"tasks"`
	Machines []runner.MachineStatus `json:"machines"`
}

func printList(ctx context.Context, s *runner.Service, asJSON bool, out, warnings io.Writer) error {
	rows, machines, err := s.Overview(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		if machines == nil {
			machines = []runner.MachineStatus{}
		}
		result := listing{Tasks: make([]listedTask, 0), Machines: machines}
		for _, row := range rows {
			if row.Live || row.Pending {
				result.Tasks = append(result.Tasks, listedTask{row.Machine, row.Root, row.ID, row.ControlAddress(), row.Status, row.CreatedMS})
			}
		}
		return json.NewEncoder(out).Encode(result)
	}
	for _, machine := range machines {
		if !machine.Available() {
			fmt.Fprintf(warnings, "warning: %s %s; task list may be incomplete\n", singleLine(machine.Name), singleLine(machineStateLabel(machine)))
		}
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "PROJECT\tTASK\tTERMINAL\tSTATE")
	for _, row := range rows {
		if row.Live || row.Pending {
			fmt.Fprintf(w, "%q\t%q\t%s\t%s\n", row.Root, row.ID, singleLine(row.ControlAddress()), singleLine(string(row.Status)))
		}
	}
	return w.Flush()
}
