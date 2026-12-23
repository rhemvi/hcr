package cli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

	"github.com/go-task/task/v3"
	"github.com/go-task/task/v3/args"
	taskerrors "github.com/go-task/task/v3/errors"
	"github.com/go-task/task/v3/internal/complete"
	"github.com/go-task/task/v3/internal/filepathext"
	"github.com/go-task/task/v3/internal/logger"
	"github.com/go-task/task/v3/internal/version"
	"github.com/go-task/task/v3/taskfile"
	"github.com/go-task/task/v3/taskfile/ast"
)

type Options struct {
	ProgramName, Usage string
	AddFlags           func(*pflag.FlagSet)
	Stdin              io.Reader
	Stdout, Stderr     io.Writer
	Engine             task.Engine
	SafeInspection     bool
	InterceptSignals   bool
}

var ErrNoTasks = errors.New("no matching tasks")

func Run(ctx context.Context, argv []string, opts Options) error {
	in, err := Parse(argv, opts)
	if err != nil {
		return err
	}
	return in.Run(ctx, opts)
}

func (in *Invocation) IsInspection() bool {
	return in.completing || in.Version || in.Help || in.Experiments || in.Init || in.Completion != "" || in.ClearCache || in.List || in.ListAll || in.Dry || in.Summary
}

func (in *Invocation) Run(ctx context.Context, opts Options) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	out := cmp.Or(opts.Stdout, io.Writer(os.Stdout))
	if in.completing {
		return in.complete(opts, out)
	}
	log := logger.Logger{Stdout: out, Stderr: cmp.Or(opts.Stderr, io.Writer(os.Stderr)), Verbose: in.Verbose, Color: in.Color}
	if in.Version {
		_, err := fmt.Fprintln(out, version.GetVersionWithBuildInfo())
		return err
	}
	if in.Help {
		fmt.Fprint(out, cmp.Or(opts.Usage, usage))
		in.set.PrintDefaults()
		return nil
	}
	if in.Experiments {
		return log.PrintExperiments()
	}
	if in.Init {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		if in.Dir != "" {
			wd = in.Dir
		}
		path := wd
		if len(in.Args) > 0 {
			name := in.Args[0]
			if filepathext.IsExtOnly(name) {
				name = filepathext.SmartJoin(filepath.Dir(name), "Taskfile"+filepath.Ext(name))
			}
			path = filepathext.SmartJoin(wd, name)
		}
		finalPath, err := task.InitTaskfile(path)
		if err != nil {
			return err
		}
		if !in.Silent {
			if in.Verbose {
				log.Outf(logger.Default, "%s\n", task.DefaultTaskfile)
			}
			log.Outf(logger.Green, "Taskfile created: %s\n", filepathext.TryAbsToRel(finalPath))
		}
		return nil
	}

	if in.Completion != "" {
		script, err := task.Completion(in.Completion)
		if err != nil {
			return err
		}
		if name := opts.ProgramName; name != "" && name != "task" {
			script = strings.NewReplacer("task", name, "TASK", strings.ToUpper(name)).Replace(script)
		}
		_, err = fmt.Fprintln(out, script)
		return err
	}
	e := in.Executor(opts)
	if err := e.Setup(); err != nil {
		return err
	}
	if in.ClearCache {
		return os.RemoveAll(filepath.Join(e.TempDir.Remote, "remote"))
	}
	if in.List || in.ListAll {
		if in.Silent {
			return e.ListTaskNames(in.ListAll)
		}
		found, err := e.ListTasks(task.NewListOptions(in.List, in.ListAll, in.ListJson, in.NoStatus, in.Nested))
		if err == nil && !found {
			return ErrNoTasks
		}
		return err
	}
	calls, err := in.calls(e)
	if err != nil {
		return err
	}
	if opts.InterceptSignals && !in.Watch {
		e.InterceptInterruptSignals()
	}
	if in.Status {
		return e.Status(ctx, calls...)
	}
	return e.Run(ctx, calls...)
}

// ValidateLocalTargets reports invalid task names before dispatching to an external executor.
// Remote graphs must be resolved by the executor with its own credentials and cache.
func (in *Invocation) ValidateLocalTargets(ctx context.Context, opts Options) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e := in.Executor(opts)
	if err := e.SetupLocal(ctx); err != nil {
		if errors.Is(err, taskfile.ErrRemoteTaskfile) {
			return nil
		}
		return err
	}
	calls, err := in.calls(e)
	if err != nil {
		return err
	}
	return e.ValidateCalls(calls...)
}

func (in *Invocation) calls(e *task.Executor) ([]*task.Call, error) {
	calls, globals := args.Parse(in.Args...)

	if len(calls) == 0 {
		calls = append(calls, &task.Call{Task: "default"})
	}

	e.Taskfile.Vars.Merge(globals, nil)

	quoted, err := args.ToQuotedString(in.Extra)
	if err != nil {
		return nil, err
	}
	specialVars := ast.NewVars()
	specialVars.Set("CLI_ARGS", ast.Var{Value: quoted})
	specialVars.Set("CLI_ARGS_LIST", ast.Var{Value: in.Extra})
	specialVars.Set("CLI_FORCE", ast.Var{Value: in.Force || in.ForceAll})
	specialVars.Set("CLI_SILENT", ast.Var{Value: in.Silent})
	specialVars.Set("CLI_VERBOSE", ast.Var{Value: in.Verbose})
	specialVars.Set("CLI_OFFLINE", ast.Var{Value: in.Offline})
	specialVars.Set("CLI_ASSUME_YES", ast.Var{Value: in.AssumeYes})
	e.Taskfile.Vars.ReverseMerge(specialVars, nil)
	return calls, nil
}

func (in *Invocation) complete(opts Options, out io.Writer) error {
	var e *task.Executor
	if complete.NeedsTaskfile(in.words, in.set) {
		opts.Stdout, opts.Stderr, opts.Stdin = io.Discard, io.Discard, strings.NewReader("")
		e = in.Executor(opts)
		e.Options(task.WithDry(true), task.WithVersionCheck(false), task.WithDisableFuzzy(true), task.WithOffline(true), task.WithDownload(false))
		if err := e.Setup(); err != nil {
			e = nil
		}
	}
	suggestions, directive := complete.Complete(e, in.set, in.words, in.completionOptions)
	buf := bufio.NewWriter(out)
	complete.Write(buf, suggestions, directive)
	return buf.Flush()
}

// Report prints a CLI error once and returns Task's exit code.
func (in *Invocation) Report(err error) int {
	if err == nil {
		return taskerrors.CodeOk
	}
	if errors.Is(err, ErrNoTasks) {
		return taskerrors.CodeUnknown
	}
	log := logger.Logger{Stdout: os.Stdout, Stderr: os.Stderr, Verbose: in.Verbose, Color: in.Color}
	emitCIErrorAnnotation(err)
	log.Errf(logger.Red, "%v\n", err)
	if run, ok := err.(*taskerrors.TaskRunError); ok && in.ExitCode {
		return run.TaskExitCode()
	}
	if taskErr, ok := err.(taskerrors.TaskError); ok {
		return taskErr.Code()
	}
	return taskerrors.CodeUnknown
}

// emitCIErrorAnnotation emits an error annotation for supported CI providers.
func emitCIErrorAnnotation(err error) {
	if isGA, _ := strconv.ParseBool(os.Getenv("GITHUB_ACTIONS")); !isGA {
		return
	}
	if e, ok := err.(*taskerrors.TaskRunError); ok {
		fmt.Fprintf(os.Stdout, "::error title=Task '%s' failed::%v\n", e.TaskName, e.Err)
		return
	}
	fmt.Fprintf(os.Stdout, "::error title=Task failed::%v\n", err)
}
