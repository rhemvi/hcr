package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/rhemvi/hcr/business/runner"
	"github.com/spf13/pflag"
)

func (o options) validateLifecycle(action string) error {
	args := o.inv.Args
	if len(o.inv.Extra) != 0 {
		return fmt.Errorf("hcr %s does not accept arguments after --", action)
	}
	var invalid string
	o.flags.Visit(func(f *pflag.Flag) {
		switch f.Name {
		case "dir", "color":
			return
		case "all":
			if action == "clean-history" {
				return
			}
		case "clean":
			if action == "kill-all" {
				return
			}
		case "taskfile":
			if action == "restart" {
				return
			}
		}
		invalid = f.Name
	})
	if invalid != "" {
		return fmt.Errorf("hcr %s does not accept --%s", action, invalid)
	}
	switch action {
	case "clean-history":
		if len(args) > 2 || len(args) == 2 && (o.all || args[1] == "") {
			return errors.New("usage: hcr clean-history [TASK | --all]")
		}
	case "kill-all", "ls", "down":
		if len(args) != 1 {
			return fmt.Errorf("usage: hcr %s", action)
		}
	case "attach", "kill", "restart":
		if len(args) != 2 || args[1] == "" {
			return fmt.Errorf("usage: hcr %s TASK|ADDRESS", action)
		}
	}
	return nil
}

func lifecycle(ctx context.Context, s *runner.Service, o options, input *os.File, out io.Writer) error {
	args := o.inv.Args
	action := args[0]
	switch action {
	case "clean-history":
		scope := runner.HistoryScope{Root: s.Root(), All: o.all}
		if len(args) == 2 {
			scope.Task = args[1]
		}
		cleaned, err := s.CleanHistory(ctx, scope)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, historyMessage(cleaned))
		return nil
	case "ls":
		return printList(ctx, s, false, out, os.Stderr)
	case "down":
		return s.Down(ctx)
	case "kill-all":
		plan, err := s.Plan(ctx, true)
		if err != nil {
			return err
		}
		if plan.Empty() {
			fmt.Fprintln(out, "Nothing to stop.")
			if !o.clean {
				return nil
			}
		}
		plan.Preview(out)
		switch {
		case plan.Empty():
			fmt.Fprint(out, "Clear finished HCR history and logs across all local projects? [y/N] ")
		case o.clean:
			fmt.Fprint(out, "Stop these HCR runs and clear history and logs across all local projects? [y/N] ")
		default:
			fmt.Fprint(out, "Stop these HCR runs across all local projects? [y/N] ")
		}
		answer := bufio.NewScanner(input)
		if !answer.Scan() {
			return answer.Err()
		}
		switch strings.ToLower(strings.TrimSpace(answer.Text())) {
		case "y", "yes":
			if !o.clean {
				return s.Shutdown(ctx, plan)
			}
			cleaned, err := s.ShutdownAndClean(ctx, plan)
			if err != nil {
				return err
			}
			fmt.Fprintln(out, historyMessage(cleaned))
			return nil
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
