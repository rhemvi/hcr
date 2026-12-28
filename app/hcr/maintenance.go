package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	taskcli "github.com/go-task/task/v3/cli"
	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
	"github.com/spf13/pflag"
)

func (o options) maintenance(flags *pflag.FlagSet) (*runner.Maintenance, error) {
	action := actionName(o.inv.Args)
	switch action {
	case "down", "kill-all", "clean-history":
	default:
		return nil, nil
	}
	if flags.ArgsLenAtDash() >= 0 {
		return nil, fmt.Errorf("%s does not accept trailing arguments", action)
	}
	var invalid string
	flags.Visit(func(f *pflag.Flag) {
		switch f.Name {
		case "on":
		case "dir":
			if action == "kill-all" || o.all {
				invalid = f.Name
			}
		case "all":
			if action != "clean-history" {
				invalid = f.Name
			}
		case "clean":
			if action != "kill-all" {
				invalid = f.Name
			}
		default:
			invalid = f.Name
		}
	})
	if invalid != "" {
		return nil, fmt.Errorf("%s --on does not support --%s", action, invalid)
	}
	m := runner.Maintenance{Action: action, Dir: o.inv.Dir, All: o.all, Clean: o.clean}
	if len(o.inv.Args) > 1 {
		if action != "clean-history" || len(o.inv.Args) != 2 || o.inv.Args[1] == "" {
			return nil, fmt.Errorf("invalid arguments for remote %s", action)
		}
		m.Task = o.inv.Args[1]
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func (o options) runMaintenance(ctx context.Context, connect func() (core.Client, error), input io.Reader, out io.Writer) error {
	client, err := connectCore(ctx, connect, false)
	if err != nil {
		return err
	}
	m := o.operation
	result, err := m.Remote(ctx, client, o.on, nil)
	if err != nil {
		return err
	}
	if m.Action == "kill-all" {
		if result.Confirmation == "" {
			fmt.Fprintf(out, "Nothing to stop on %q.\n", o.on)
			return nil
		}
		prompt := "Stop these HCR runs"
		if m.Clean {
			prompt = "Stop these HCR runs and clear history and logs across all projects"
			if result.Preview == "" {
				prompt = "Clear history and logs across all projects"
			}
		}
		if _, err := fmt.Fprintf(out, "Remote machine %q\n%s%s on %q? [y/N] ", o.on, result.Preview, prompt, o.on); err != nil {
			return err
		}
		answer := bufio.NewScanner(input)
		if !answer.Scan() {
			return answer.Err()
		}
		switch strings.ToLower(strings.TrimSpace(answer.Text())) {
		case "y", "yes":
			result, err = m.Remote(ctx, client, o.on, &result)
			if err != nil {
				return err
			}
		default:
			fmt.Fprintln(out, "Cancelled.")
			return nil
		}
	}
	if m.Action == "clean-history" || m.Clean {
		fmt.Fprintf(out, "%q: %s\n", o.on, historyMessage(result.Cleaned))
	}
	return nil
}

// Core sets the working directory on the selected machine before starting HCR.
func receiveMaintenance(ctx context.Context, args []string) error {
	if len(args) != 4 {
		return errors.New("invalid remote maintenance request")
	}
	var m runner.Maintenance
	if err := json.Unmarshal([]byte(args[3]), &m); err != nil {
		return err
	}
	client, err := coreClient()
	if err != nil {
		return err
	}
	p, err := project.Current(taskcli.Invocation{})
	if err != nil {
		return err
	}
	result, err := runner.New(p, client, "").Maintain(ctx, m, args[0], args[1], args[2])
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
