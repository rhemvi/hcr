package task

import (
	"context"
	"io"

	"github.com/go-task/task/v3/internal/execext"
	"github.com/go-task/task/v3/taskfile/ast"
)

type Engine interface {
	Execute(ctx context.Context, cmd Command) error
	State(name, state, detail string)
}

type Command struct {
	Task                string
	Script              string
	Dir                 string
	Env                 []string
	PosixOpts, BashOpts []string
	Coreutils           string
	Stdout, Stderr      io.Writer `json:"-"`
	Ready               *ast.Ready
	Final               bool
	Deferred            bool
	Direct              bool
	Interactive         bool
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
		e.Engine.State(name, "blocked", err.Error())
	case err != nil:
		e.Engine.State(name, "failed", err.Error())
	default:
		e.Engine.State(name, "completed", "")
	}
}
