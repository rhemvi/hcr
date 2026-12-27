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

// Command-specific flags such as logs -f and ls -j have different meanings in Task.
func scopedCommand(argv []string) (string, []string) {
	i := 0
	for i < len(argv) {
		switch {
		case argv[i] == "-d" || argv[i] == "--dir":
			i += 2
		case strings.HasPrefix(argv[i], "--dir=") || strings.HasPrefix(argv[i], "-d") && len(argv[i]) > 2:
			i++
		case argv[i] == "logs" || argv[i] == "ls":
			if i == 0 {
				return argv[i], argv[1:]
			}
			return argv[i], append(argv[:i:i], argv[i+1:]...)
		default:
			return "", nil
		}
	}
	return "", nil
}

func listCLI(ctx context.Context, args []string, connect func() (core.Client, error), out, warnings io.Writer) error {
	const usage = "usage: hcr ls [--json] [-d DIR]"
	flags := pflag.NewFlagSet("ls", pflag.ContinueOnError)
	flags.SetOutput(out)
	dir := flags.StringP("dir", "d", "", "Local project directory")
	asJSON := flags.BoolP("json", "j", false, "Print active tasks and machine states as JSON")
	help := flags.BoolP("help", "h", false, "Show this help")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *help {
		_, err := fmt.Fprintf(out, "%s\n%s", usage, flags.FlagUsages())
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(usage)
	}
	o, err := parse([]string{"--dir=" + *dir}, io.Discard)
	if err != nil {
		return err
	}
	p, err := project.Current(o.inv)
	if err != nil {
		return err
	}
	client, err := connect()
	if err != nil {
		return err
	}
	return printList(ctx, runner.New(p, client, ""), *asJSON, out, warnings)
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
