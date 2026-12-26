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
)

type Project struct {
	Root          string
	Invocation    taskcli.Invocation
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

// ValidateTargets identifies a single parent even when its first command is another task.
func (p Project) ValidateTargets(ctx context.Context, in *taskcli.Invocation) (string, error) {
	if in.Status {
		return "", nil
	}
	opts := taskcli.Options{}
	if p.StdinTaskfile != nil {
		opts.Stdin = strings.NewReader(*p.StdinTaskfile)
	}
	executor := in.Executor(opts)
	if err := executor.SetupLocal(ctx); err != nil {
		if errors.Is(err, taskfile.ErrRemoteTaskfile) {
			return "", nil
		}
		return "", err
	}
	calls, globals := args.Parse(in.Args...)
	if len(calls) == 0 {
		calls = []*task.Call{{Task: "default"}}
	}
	executor.Taskfile.Vars.Merge(globals, nil)
	if err := executor.ValidateCalls(calls...); err != nil {
		return "", err
	}
	if len(calls) != 1 {
		return "", nil
	}
	target, err := executor.GetTask(calls[0])
	if err != nil {
		return "", err
	}
	if strings.Contains(target.Task, "*") {
		return calls[0].Task, nil
	}
	return target.Task, nil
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
	p.loadDefinitions(e)
	return nil
}

// FromHome loads local definitions without running commands or downloading includes.
func FromHome(ctx context.Context, directory string) (Project, error) {
	if !filepath.IsLocal(directory) {
		return Project{}, errors.New("expected a home-relative project directory")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Project{}, err
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return Project{}, err
	}
	p, err := Current(taskcli.Invocation{Dir: filepath.Join(home, directory)})
	if err != nil {
		return Project{}, err
	}
	relative, err := filepath.Rel(home, p.Root)
	if err != nil || !filepath.IsLocal(relative) {
		return Project{}, errors.New("project directory is outside the home directory")
	}
	for _, name := range taskfile.DefaultTaskfiles {
		if info, err := os.Stat(filepath.Join(p.Root, name)); err == nil && info.Mode().IsRegular() {
			e := p.Invocation.Executor(taskcli.Options{Stdout: io.Discard, Stderr: io.Discard})
			if err := e.SetupLocal(ctx); err != nil {
				return Project{}, err
			}
			p.loadDefinitions(e)
			return p, nil
		}
	}
	return Project{}, errors.New("no Taskfile in this directory")
}

func (p *Project) loadDefinitions(e *task.Executor) {
	for name, t := range e.Taskfile.Tasks.All(nil) {
		if !t.Internal {
			p.Tasks = append(p.Tasks, Definition{Name: name, Description: t.Desc})
		}
	}
}
