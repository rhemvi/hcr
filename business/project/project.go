package project

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-task/task/v3"
	"github.com/go-task/task/v3/args"
	taskcli "github.com/go-task/task/v3/cli"
	"github.com/go-task/task/v3/taskfile"
	"github.com/go-task/task/v3/taskfile/ast"
)

type Project struct {
	Root          string
	Invocation    taskcli.Invocation
	AssumeYesSet  bool
	StdinTaskfile *string
	Tasks         []Definition
}

type Definition struct {
	Name        string
	Description string
}

// Current pins Task discovery to the selected directory, never an ancestor.
func Current(in taskcli.Invocation) (Project, error) {
	root, err := filepath.Abs(in.Dir)
	if err != nil {
		return Project{}, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return Project{}, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return Project{}, err
	}
	if !info.IsDir() {
		return Project{}, fmt.Errorf("%s is not a directory", root)
	}
	in.Dir = root
	switch {
	case in.Entrypoint == "":
		in.Entrypoint = root
	case in.Entrypoint != "-" && !filepath.IsAbs(in.Entrypoint) && !taskfile.IsRemoteEntrypoint(in.Entrypoint):
		in.Entrypoint = filepath.Join(root, in.Entrypoint)
	}
	return Project{Root: root, Invocation: in}, nil
}

// ReadStdin snapshots a piped Taskfile before handing execution to another terminal.
func (p *Project) ReadStdin(input io.Reader) error {
	if p.Invocation.Entrypoint != "-" {
		return nil
	}
	var text strings.Builder
	if _, err := io.Copy(&text, input); err != nil {
		return err
	}
	content := text.String()
	p.StdinTaskfile = &content
	return nil
}

var ErrDetachedStatus = errors.New("--status cannot be combined with --detach")

type Target struct {
	Name         string
	WatchIgnored bool
}

// ValidateTargets identifies a single parent even when its first command is another task.
func (p Project) ValidateTargets(ctx context.Context, in *taskcli.Invocation) (Target, error) {
	if in.Status {
		return Target{}, ErrDetachedStatus
	}
	opts := taskcli.Options{}
	if p.StdinTaskfile != nil {
		opts.Stdin = strings.NewReader(*p.StdinTaskfile)
	}
	executor := in.Executor(opts)
	if err := executor.SetupLocal(ctx); err != nil {
		if errors.Is(err, taskfile.ErrRemoteTaskfile) {
			return Target{WatchIgnored: in.Watch}, nil
		}
		return Target{}, err
	}
	calls := managedCalls(executor, in)
	if err := executor.ValidateCalls(calls...); err != nil {
		return Target{}, err
	}
	return managedTarget(executor, calls)
}

func managedCalls(executor *task.Executor, in *taskcli.Invocation) []*task.Call {
	calls, globals := args.Parse(in.Args...)
	if len(calls) == 0 {
		calls = []*task.Call{{Task: "default"}}
	}
	executor.Taskfile.Vars.Merge(globals, nil)
	return calls
}

// Task only enters its watch loop for top-level calls.
func managedTarget(executor *task.Executor, calls []*task.Call) (Target, error) {
	result := Target{WatchIgnored: executor.Watch}
	for _, call := range calls {
		target, err := executor.GetTask(call)
		if err != nil {
			return Target{}, err
		}
		if target.Watch {
			result.WatchIgnored = true
		}
		if len(calls) == 1 {
			result.Name = target.Task
			if strings.Contains(result.Name, "*") {
				result.Name = call.Task
			}
		}
	}
	return result, nil
}

// RunManaged disables watch on the loaded graph, including downloads deferred by SetupLocal.
func RunManaged(ctx context.Context, in *taskcli.Invocation, opts taskcli.Options) error {
	if in.Status {
		return ErrDetachedStatus
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	executor := in.Executor(opts)
	if err := executor.Setup(); err != nil {
		return err
	}
	calls := managedCalls(executor, in)
	executor.Watch = false
	for t := range executor.Taskfile.Tasks.Values(nil) {
		t.Watch = false
	}
	if err := setCLIVars(executor, in); err != nil {
		return err
	}
	return executor.Run(ctx, calls...)
}

// Mirror the pinned Task CLI's unexported Invocation.calls bindings.
func setCLIVars(executor *task.Executor, in *taskcli.Invocation) error {
	quoted, err := args.ToQuotedString(in.Extra)
	if err != nil {
		return err
	}
	vars := ast.NewVars()
	vars.Set("CLI_ARGS", ast.Var{Value: quoted})
	vars.Set("CLI_ARGS_LIST", ast.Var{Value: in.Extra})
	vars.Set("CLI_FORCE", ast.Var{Value: in.Force || in.ForceAll})
	vars.Set("CLI_SILENT", ast.Var{Value: in.Silent})
	vars.Set("CLI_VERBOSE", ast.Var{Value: in.Verbose})
	vars.Set("CLI_OFFLINE", ast.Var{Value: in.Offline})
	vars.Set("CLI_ASSUME_YES", ast.Var{Value: in.AssumeYes})
	executor.Taskfile.Vars.ReverseMerge(vars, nil)
	return nil
}

// Discover never runs Taskfile shell expressions or requires a local Taskfile.
func (p *Project) Discover() error {
	if p.Invocation.Entrypoint == p.Root {
		found := false
		for _, name := range taskfile.DefaultTaskfiles {
			if _, err := os.Stat(filepath.Join(p.Root, name)); err == nil || !os.IsNotExist(err) {
				found = true
				break
			}
		}
		if !found {
			return nil
		}
	}
	e := p.Invocation.Executor(taskcli.Options{})
	if p.StdinTaskfile != nil {
		e.Stdin = strings.NewReader(*p.StdinTaskfile)
	}
	e.Dry = true
	if err := e.Setup(); err != nil {
		return err
	}
	for name, t := range e.Taskfile.Tasks.All(nil) {
		if !t.Internal {
			p.Tasks = append(p.Tasks, Definition{Name: name, Description: t.Desc})
		}
	}
	return nil
}
