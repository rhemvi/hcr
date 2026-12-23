package task

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	taskerrors "github.com/go-task/task/v3/errors"
	"github.com/go-task/task/v3/internal/execext"
	"github.com/go-task/task/v3/taskfile/ast"
)

type Engine interface {
	Execute(ctx context.Context, cmd Command) error
	State(name, state, detail string)
}

type Command struct {
	Task                string
	Announcement        string `json:"-"`
	Script              string
	Dir                 string
	Env                 []string
	PosixOpts, BashOpts []string
	Coreutils           string
	Stdout, Stderr      io.Writer `json:"-"`
	Ready               *ast.Ready
	Final               bool
	Deferred            bool
	Interactive         bool
}

type ReadinessRequiresEngineError struct {
	Task string
}

func (err *ReadinessRequiresEngineError) Error() string {
	return fmt.Sprintf("task: %q: ready requires an execution engine", err.Task)
}

// Reject static readiness dependencies before starting any parallel work.
// Templated calls are checked in RunTask once their names are resolved.
func (e *Executor) checkNativeTargets(calls []*Call) error {
	seen := make(map[*ast.Task]bool)
	var visit func(string) error
	visit = func(name string) error {
		if name == "" || strings.Contains(name, "{{") {
			return nil
		}
		matches, err := e.FindMatchingTasks(&Call{Task: name})
		if err != nil || len(matches) == 0 {
			return err
		}
		t := matches[0].Task
		if seen[t] || !shouldRunOnCurrentPlatform(t.Platforms) {
			return nil
		}
		seen[t] = true
		if t.Ready != nil {
			return &ReadinessRequiresEngineError{Task: t.Task}
		}
		for _, dep := range t.Deps {
			if err := visit(dep.Task); err != nil {
				return err
			}
		}
		for _, cmd := range t.Cmds {
			if err := visit(cmd.Task); err != nil {
				return err
			}
		}
		return nil
	}
	for _, call := range calls {
		if err := visit(call.Task); err != nil {
			return err
		}
	}
	return nil
}

func RunShell(ctx context.Context, cmd Command, stdin io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return execext.RunCommand(ctx, &execext.RunCommandOptions{
		Command:   cmd.Script,
		Dir:       cmd.Dir,
		Env:       cmd.Env,
		PosixOpts: cmd.PosixOpts,
		BashOpts:  cmd.BashOpts,
		Coreutils: execext.CoreutilsMode(cmd.Coreutils),
		Stdin:     stdin,
		Stdout:    cmd.Stdout,
		Stderr:    cmd.Stderr,
	})
}

func (e *Executor) finishTask(ctx context.Context, name string, blocked bool, err error) {
	switch {
	case ctx.Err() != nil:
		e.Engine.State(name, "stopped", ctx.Err().Error())
	case blocked:
		var dependency string
		if run, ok := errors.AsType[*taskerrors.TaskRunError](err); ok {
			dependency = run.TaskName
		} else if timeout, ok := errors.AsType[*taskerrors.TaskTimeoutError](err); ok {
			dependency = timeout.TaskName
		}
		e.Engine.State(name, "blocked", dependency)
	case err != nil:
		detail := "Task failed"
		switch failure := err.(type) {
		case *taskerrors.TaskMissingRequiredVarsError:
			detail = failure.Error()
		case *taskerrors.TaskTimeoutError:
			detail = failure.Error()
		case *taskerrors.TaskRunError:
			detail = "Nested task failed: " + failure.TaskName
		}
		e.Engine.State(name, "failed", detail)
	default:
		e.Engine.State(name, "completed", "")
	}
}
