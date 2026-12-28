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
	"golang.org/x/term"
)

func (o options) lifecycleFlag(action, name string) bool {
	switch name {
	case "help", "yes":
		return true
	case "dir":
		return action != "kill-all" && (action != "clean-history" || !o.all)
	case "all":
		return action == "clean-history"
	case "clean":
		return action == "kill-all"
	case "color", "taskfile", "on":
		return action == "restart"
	}
	return false
}

func (o options) validateLifecycle(action string) error {
	args := o.inv.Args
	if len(o.inv.Extra) != 0 || action == "down" && o.flags.ArgsLenAtDash() >= 0 {
		return fmt.Errorf("hcr %s does not accept arguments after --", action)
	}
	var invalid string
	o.flags.Visit(func(f *pflag.Flag) {
		if !o.lifecycleFlag(action, f.Name) {
			invalid = f.Name
		}
	})
	if o.inv.Dry {
		invalid = "dry"
	}
	if invalid == "dir" {
		if action == "kill-all" {
			return errors.New("hcr kill-all does not accept --dir; use hcr down -d DIR to stop one project")
		}
		return errors.New("hcr clean-history --all does not accept --dir; use hcr clean-history -d DIR for one project")
	}
	if invalid != "" {
		return fmt.Errorf("hcr %s does not accept --%s; for a Taskfile task use hcr run %s --%s", action, invalid, action, invalid)
	}
	switch action {
	case "clean-history":
		if len(args) > 2 || len(args) == 2 && (o.all || args[1] == "") {
			return errors.New("usage: hcr clean-history [TASK | --all]")
		}
	case "kill-all", "down":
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

func askYes(ctx context.Context, input io.Reader, out io.Writer, question string) (bool, error) {
	if _, err := fmt.Fprint(out, question, " [y/N] "); err != nil {
		return false, err
	}
	type answer struct {
		line string
		err  error
	}
	reply := make(chan answer, 1)
	go func() {
		line, err := bufio.NewReader(input).ReadString('\n')
		reply <- answer{line, err}
	}()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case a := <-reply:
		if a.err != nil {
			return false, a.err
		}
		text := strings.TrimSpace(a.line)
		return strings.EqualFold(text, "y") || strings.EqualFold(text, "yes"), nil
	}
}

func confirmAction(ctx context.Context, input *os.File, out io.Writer, question string) (bool, error) {
	file, isFile := out.(*os.File)
	if !term.IsTerminal(int(input.Fd())) || isFile && !term.IsTerminal(int(file.Fd())) {
		return false, errors.New("confirmation requires a terminal; use --yes for non-interactive execution")
	}
	ok, err := askYes(ctx, input, out, question)
	if errors.Is(err, io.EOF) {
		return false, errors.New("confirmation not received; use --yes for non-interactive execution")
	}
	if err == nil && !ok {
		fmt.Fprintln(out, "Cancelled.")
	}
	return ok, err
}

func lifecycle(ctx context.Context, s *runner.Service, o options, input *os.File, out io.Writer) error {
	args := o.inv.Args
	action := args[0]
	switch action {
	case "clean-history":
		scope := runner.HistoryScope{Root: s.Root(), All: o.all}
		if len(args) == 2 {
			scope.Task = args[1]
		} else if !o.yes() {
			question := "Clear finished HCR history and logs across all local projects?"
			if !o.all {
				question = fmt.Sprintf("Clear finished HCR history and logs for project %q?", scope.Root)
			}
			if ok, err := confirmAction(ctx, input, out, question); !ok {
				return err
			}
		}
		cleaned, err := s.CleanHistory(ctx, scope)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, historyMessage(cleaned))
		return nil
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
		if !o.yes() {
			question := "Stop these HCR runs across all local projects?"
			if plan.Empty() {
				question = "Clear finished HCR history and logs across all local projects?"
			} else if o.clean {
				question = "Stop these HCR runs and clear history and logs across all local projects?"
			}
			if ok, err := confirmAction(ctx, input, out, question); !ok {
				return err
			}
		}
		if !o.clean {
			return s.Shutdown(ctx, plan)
		}
		cleaned, err := s.ShutdownAndClean(ctx, plan)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, historyMessage(cleaned))
		return nil
	}
	row, err := s.Find(ctx, args[1])
	if err != nil {
		return err
	}
	switch action {
	case "attach":
		return s.Attach(ctx, row, input, out)
	case "restart":
		receipt, err := s.Restart(ctx, row)
		if err == nil {
			printWatchNotice(receipt)
		}
		return err
	default:
		return s.Stop(ctx, row)
	}
}
