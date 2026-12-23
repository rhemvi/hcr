package cli

import (
	"cmp"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/spf13/pflag"
	"golang.org/x/term"

	"github.com/go-task/task/v3"
	"github.com/go-task/task/v3/args"
	"github.com/go-task/task/v3/errors"
	"github.com/go-task/task/v3/experiments"
	"github.com/go-task/task/v3/internal/complete"
	"github.com/go-task/task/v3/internal/env"
	"github.com/go-task/task/v3/internal/logger"
	"github.com/go-task/task/v3/internal/sort"
	"github.com/go-task/task/v3/taskfile"
	"github.com/go-task/task/v3/taskfile/ast"
	"github.com/go-task/task/v3/taskrc"
	taskrcast "github.com/go-task/task/v3/taskrc/ast"
)

const usage = `Usage: task [flags...] [task...]

Runs the specified task(s). Falls back to the "default" task if no task name
was specified, or lists all tasks if an unknown task name was specified.

Example: 'task hello' with the following 'Taskfile.yml' file will generate an
'output.txt' file with the content "hello".

'''
version: '3'
tasks:
  hello:
    cmds:
      - echo "I am going to write a file named 'output.txt' now."
      - echo "hello" > output.txt
    generates:
      - output.txt
'''

Options:
`

type Invocation struct {
	Version             bool
	Help                bool
	Init                bool
	Completion          string
	List                bool
	ListAll             bool
	ListJson            bool
	TaskSort            string
	Status              bool
	NoStatus            bool
	Nested              bool
	Insecure            bool
	Force               bool
	ForceAll            bool
	Watch               bool
	Verbose             bool
	Silent              bool
	DisableFuzzy        bool
	AssumeYes           bool
	Dry                 bool
	Summary             bool
	ExitCode            bool
	Parallel            bool
	Concurrency         int
	Dir                 string
	Entrypoint          string
	Output              ast.Output
	Color               bool
	Interval            time.Duration
	Failfast            bool
	Global              bool
	Experiments         bool
	Download            bool
	Offline             bool
	TrustedHosts        []string
	remoteHeaders       taskfile.HeadersByHost
	ClearCache          bool
	Timeout             time.Duration
	CacheExpiryDuration time.Duration
	RemoteCacheDir      string
	CACert              string
	Cert                string
	CertKey             string
	Interactive         bool
	TempDir             string
	Coreutils           string
	Args, Extra         []string
	ConfigDir           string
	set                 *pflag.FlagSet
	completing          bool
	words               []string
	completionOptions   complete.Options
}

// Parse resolves Task configuration and flags without running a task.
func Parse(argv []string, opts Options) (Invocation, error) {
	var in Invocation
	if len(argv) > 0 && argv[0] == complete.CommandName {
		in.completing = true
		in.completionOptions, argv = complete.ParseOptions(argv[1:])
		in.words = argv
	}
	probe := pflag.NewFlagSet("config", pflag.ContinueOnError)
	probe.SetOutput(io.Discard)
	probe.ParseErrorsAllowlist.UnknownFlags = true
	var dir, entrypoint string
	var global bool
	probe.StringVarP(&dir, "dir", "d", "", "")
	probe.StringVarP(&entrypoint, "taskfile", "t", "", "")
	probe.BoolVarP(&global, "global", "g", false, "")
	_ = probe.Parse(argv)
	if global {
		dir, _ = os.UserHomeDir()
	}
	configDir, err := filepath.Abs(cmp.Or(dir, filepath.Dir(entrypoint)))
	if err != nil {
		return in, err
	}
	in.ConfigDir = configDir
	config := in.loadConfig()
	if config != nil && config.Coreutils != nil {
		in.Coreutils = *config.Coreutils
	}
	fs := pflag.NewFlagSet(cmp.Or(opts.ProgramName, "task"), pflag.ContinueOnError)
	fs.SetOutput(cmp.Or(opts.Stdout, io.Writer(os.Stdout)))
	fs.Usage = func() {}
	if opts.AddFlags != nil {
		opts.AddFlags(fs)
	}
	in.set = fs
	fs.BoolVar(&in.Version, "version", false, "Show Task version.")
	fs.BoolVarP(&in.Help, "help", "h", false, "Shows Task usage.")
	fs.BoolVarP(&in.Init, "init", "i", false, "Creates a new Taskfile.yml in the current folder.")
	fs.StringVar(&in.Completion, "completion", "", "Generates shell completion script.")
	fs.BoolVarP(&in.List, "list", "l", false, "Lists tasks with description of current Taskfile.")
	fs.BoolVarP(&in.ListAll, "list-all", "a", false, "Lists tasks with or without a description.")
	fs.BoolVarP(&in.ListJson, "json", "j", false, "Formats task list as JSON.")
	fs.StringVar(&in.TaskSort, "sort", "", "Changes the order of the tasks when listed. [default|alphanumeric|none].")
	fs.BoolVar(&in.Status, "status", false, "Exits with non-zero exit code if any of the given tasks is not up-to-date.")
	fs.BoolVar(&in.NoStatus, "no-status", false, "Ignore status when listing tasks as JSON")
	fs.BoolVar(&in.Nested, "nested", false, "Nest namespaces when listing tasks as JSON")
	fs.BoolVar(&in.Insecure, "insecure", getConfig(config, "REMOTE_INSECURE", func() *bool { return config.Remote.Insecure }, false), "Forces Task to download Taskfiles over insecure connections.")
	fs.BoolVarP(&in.Watch, "watch", "w", false, "Enables watch of the given task.")
	fs.BoolVarP(&in.Verbose, "verbose", "v", getConfig(config, "VERBOSE", func() *bool { return config.Verbose }, false), "Enables verbose mode.")
	fs.BoolVarP(&in.Silent, "silent", "s", getConfig(config, "SILENT", func() *bool { return config.Silent }, false), "Disables echoing.")
	fs.BoolVar(&in.DisableFuzzy, "disable-fuzzy", getConfig(config, "DISABLE_FUZZY", func() *bool { return config.DisableFuzzy }, false), "Disables fuzzy matching for task names.")
	fs.BoolVarP(&in.AssumeYes, "yes", "y", getConfig(config, "ASSUME_YES", func() *bool { return nil }, false), "Assume \"yes\" as answer to all prompts.")
	fs.BoolVar(&in.Interactive, "interactive", getConfig(config, "INTERACTIVE", func() *bool { return config.Interactive }, false), "Prompt for missing required variables.")
	fs.BoolVarP(&in.Parallel, "parallel", "p", false, "Executes tasks provided on command line in parallel.")
	fs.BoolVarP(&in.Dry, "dry", "n", getConfig(config, "DRY", func() *bool { return nil }, false), "Compiles and prints tasks in the order that they would be run, without executing them.")
	fs.BoolVar(&in.Summary, "summary", false, "Show summary about a task.")
	fs.BoolVarP(&in.ExitCode, "exit-code", "x", false, "Pass-through the exit code of the task command.")
	fs.StringVarP(&in.Dir, "dir", "d", "", "Sets the directory in which Task will execute and look for a Taskfile.")
	fs.StringVarP(&in.Entrypoint, "taskfile", "t", "", `Choose which Taskfile to run. Defaults to "Taskfile.yml".`)
	fs.StringVar(&in.TempDir, "temp-dir", getConfig(config, "TEMP_DIR", func() *string { return config.TempDir }, ""), "Sets the directory used to store Task temporary files, such as checksums. Relative paths are relative to the root Taskfile.")
	fs.StringVarP(&in.Output.Name, "output", "o", getConfig(config, "OUTPUT", func() *string { return nil }, ""), "Sets output style: [interleaved|group|prefixed].")
	fs.StringVar(&in.Output.Group.Begin, "output-group-begin", getConfig(config, "OUTPUT_GROUP_BEGIN", func() *string { return nil }, ""), "Message template to print before a task's grouped output.")
	fs.StringVar(&in.Output.Group.End, "output-group-end", getConfig(config, "OUTPUT_GROUP_END", func() *string { return nil }, ""), "Message template to print after a task's grouped output.")
	fs.BoolVar(&in.Output.Group.ErrorOnly, "output-group-error-only", getConfig(config, "OUTPUT_GROUP_ERROR_ONLY", func() *bool { return nil }, false), "Swallow output from successful tasks.")
	fs.BoolVarP(&in.Color, "color", "c", getConfig(config, "COLOR", func() *bool { return config.Color }, true), "Colored output. Enabled by default. Set flag to false or use NO_COLOR=1 to disable.")
	fs.IntVarP(&in.Concurrency, "concurrency", "C", getConfig(config, "CONCURRENCY", func() *int { return config.Concurrency }, 0), "Limit number of tasks to run concurrently.")
	fs.DurationVarP(&in.Interval, "interval", "I", 0, "Interval to watch for changes.")
	fs.BoolVarP(&in.Failfast, "failfast", "F", getConfig(config, "FAILFAST", func() *bool { return &config.Failfast }, false), "When running tasks in parallel, stop all tasks if one fails.")
	fs.BoolVarP(&in.Global, "global", "g", false, "Runs global Taskfile, from $HOME/{T,t}askfile.{yml,yaml}.")
	fs.BoolVar(&in.Experiments, "experiments", false, "Lists all the available experiments and whether or not they are enabled.")
	fs.BoolVar(&in.Download, "download", false, "Forces task to download remote Taskfiles and ignore any cached versions.")
	fs.BoolVar(&in.Offline, "offline", getConfig(config, "REMOTE_OFFLINE", func() *bool { return config.Remote.Offline }, false), "Forces Task to only use local or cached Taskfiles.")
	fs.StringSliceVar(&in.TrustedHosts, "trusted-hosts", getConfig(config, "REMOTE_TRUSTED_HOSTS", func() *[]string { return &config.Remote.TrustedHosts }, nil), "List of trusted hosts for remote Taskfiles (comma-separated).")
	fs.DurationVar(&in.Timeout, "timeout", getConfig(config, "REMOTE_TIMEOUT", func() *time.Duration { return config.Remote.Timeout }, time.Second*10), "Timeout for downloading remote Taskfiles.")
	fs.BoolVar(&in.ClearCache, "clear-cache", false, "Clear the remote cache.")
	fs.DurationVar(&in.CacheExpiryDuration, "expiry", getConfig(config, "REMOTE_CACHE_EXPIRY", func() *time.Duration { return config.Remote.CacheExpiry }, 0), "Expiry duration for cached remote Taskfiles.")
	fs.StringVar(&in.RemoteCacheDir, "remote-cache-dir", getConfig(config, "REMOTE_CACHE_DIR", func() *string { return config.Remote.CacheDir }, env.GetTaskEnv("REMOTE_DIR")), "Directory to cache remote Taskfiles.")
	fs.StringVar(&in.CACert, "cacert", getConfig(config, "REMOTE_CACERT", func() *string { return config.Remote.CACert }, ""), "Path to a custom CA certificate for HTTPS connections.")
	fs.StringVar(&in.Cert, "cert", getConfig(config, "REMOTE_CERT", func() *string { return config.Remote.Cert }, ""), "Path to a client certificate for HTTPS connections.")
	fs.StringVar(&in.CertKey, "cert-key", getConfig(config, "REMOTE_CERT_KEY", func() *string { return config.Remote.CertKey }, ""), "Path to a client certificate key for HTTPS connections.")

	if experiments.GentleForce.Enabled() {
		fs.BoolVarP(&in.Force, "force", "f", false, "Forces execution of the directly called task.")
		fs.BoolVar(&in.ForceAll, "force-all", false, "Forces execution of the called task and all its dependant tasks.")
	} else {
		fs.BoolVarP(&in.ForceAll, "force", "f", false, "Forces execution even when the task is up-to-date.")
	}

	fs.ParseErrorsAllowlist.UnknownFlags = in.completing
	err = fs.Parse(argv)
	if !in.completing {
		if err != nil {
			return in, err
		}
		if err = in.validate(); err != nil {
			return in, err
		}
	}
	if in.Global {
		in.Dir, err = os.UserHomeDir()
		if err != nil {
			return in, err
		}
	}
	if os.Getenv("NO_COLOR") != "" {
		in.Color = false
	} else if !fs.Changed("color") && env.GetTaskEnv("COLOR") == "" && (config == nil || config.Color == nil) {
		file, ok := cmp.Or(opts.Stdout, io.Writer(os.Stdout)).(*os.File)
		terminal := ok && os.Getenv("TERM") != "dumb" && term.IsTerminal(int(file.Fd()))
		in.Color = os.Getenv("FORCE_COLOR") != "" || isCI() || terminal
	}
	if !in.completing {
		if err := experiments.Validate(); err != nil {
			log := logger.Logger{Stderr: cmp.Or(opts.Stderr, io.Writer(os.Stderr)), Color: in.Color}
			log.Warnf("%s\n", err)
		}
	}
	in.Args, in.Extra = args.Get(fs)
	return in, nil
}

func (in *Invocation) loadConfig() *taskrcast.TaskRC {
	config, _ := taskrc.GetConfig(in.ConfigDir)
	experiments.ParseWithConfig(in.ConfigDir, config)
	in.remoteHeaders = remoteHeaders(config)
	return config
}

func isCI() bool {
	ci, _ := strconv.ParseBool(os.Getenv("CI"))
	return ci
}

func (in *Invocation) validate() error {
	if in.Download && in.Offline {
		return errors.New("task: You can't set both --download and --offline flags")
	}

	if in.Download && in.ClearCache {
		return errors.New("task: You can't set both --download and --clear-cache flags")
	}

	if in.Global && in.Dir != "" {
		return errors.New("task: You can't set both --global and --dir")
	}

	if in.Output.Name != "group" {
		if in.Output.Group.Begin != "" {
			return errors.New("task: You can't set --output-group-begin without --output=group")
		}
		if in.Output.Group.End != "" {
			return errors.New("task: You can't set --output-group-end without --output=group")
		}
		if in.Output.Group.ErrorOnly {
			return errors.New("task: You can't set --output-group-error-only without --output=group")
		}
	}

	if in.List && in.ListAll {
		return errors.New("task: cannot use --list and --list-all at the same time")
	}

	if in.ListJson && !in.List && !in.ListAll {
		return errors.New("task: --json only applies to --list or --list-all")
	}

	if in.NoStatus && !in.ListJson {
		return errors.New("task: --no-status only applies to --json with --list or --list-all")
	}

	if in.Nested && !in.ListJson {
		return errors.New("task: --nested only applies to --json with --list or --list-all")
	}

	// Validate certificate flags
	if (in.Cert != "" && in.CertKey == "") || (in.Cert == "" && in.CertKey != "") {
		return errors.New("task: --cert and --cert-key must be provided together")
	}

	return nil
}

// Executor prepares Task with the parsed options and an optional execution engine.
func (in *Invocation) Executor(opts Options) *task.Executor {
	if in.set == nil {
		in.loadConfig()
	}
	safe := opts.SafeInspection && in.IsInspection()
	e := task.NewExecutor()
	e.Engine = opts.Engine
	if opts.Stdin != nil {
		e.Stdin = opts.Stdin
	}
	if opts.Stdout != nil {
		e.Stdout = opts.Stdout
	}
	if opts.Stderr != nil {
		e.Stderr = opts.Stderr
	}
	var sorter sort.Sorter
	switch in.TaskSort {
	case "none":
		sorter = sort.NoSort
	case "alphanumeric":
		sorter = sort.AlphaNumeric
	default:
		sorter = sort.AlphaNumericWithRootTasksFirst
	}

	e.Options(
		task.WithDir(in.Dir),
		task.WithEntrypoint(in.Entrypoint),
		task.WithForce(in.Force),
		task.WithForceAll(in.ForceAll),
		task.WithInsecure(in.Insecure),
		task.WithDownload(in.Download),
		task.WithOffline(in.Offline),
		task.WithTrustedHosts(in.TrustedHosts),
		task.WithRemoteHeaders(in.remoteHeaders),
		task.WithTimeout(in.Timeout),
		task.WithCacheExpiryDuration(in.CacheExpiryDuration),
		task.WithRemoteCacheDir(in.RemoteCacheDir),
		task.WithCACert(in.CACert),
		task.WithCert(in.Cert),
		task.WithCertKey(in.CertKey),
		task.WithWatch(in.Watch),
		task.WithVerbose(in.Verbose),
		task.WithSilent(in.Silent),
		task.WithDisableFuzzy(in.DisableFuzzy),
		task.WithAssumeYes(in.AssumeYes),
		task.WithInteractive(in.Interactive),
		task.WithDry(in.Dry || safe),
		task.WithSummary(in.Summary),
		task.WithParallel(in.Parallel),
		task.WithColor(in.Color),
		task.WithConcurrency(in.Concurrency),
		task.WithInterval(in.Interval),
		task.WithOutputStyle(in.Output),
		task.WithTaskSorter(sorter),
		task.WithVersionCheck(true),
		task.WithFailfast(in.Failfast),
		task.WithTempDirPath(in.TempDir),
		task.WithCoreutils(in.Coreutils),
	)

	return e
}

// The last entry for each host wins, matching config file merging.
func remoteHeaders(config *taskrcast.TaskRC) taskfile.HeadersByHost {
	if config == nil || len(config.Remote.Headers) == 0 {
		return nil
	}
	byHost := make(taskfile.HeadersByHost, len(config.Remote.Headers))
	for _, entry := range config.Remote.Headers {
		byHost[entry.Host] = entry.Headers
	}
	return byHost
}

// getConfig extracts a config value with priority: env var > taskrc config > fallback
func getConfig[T any](config *taskrcast.TaskRC, envKey string, fieldFunc func() *T, fallback T) T {
	if envKey != "" {
		if val, ok := getEnvAs[T](envKey); ok {
			return val
		}
	}
	if config != nil {
		if field := fieldFunc(); field != nil {
			return *field
		}
	}
	return fallback
}

// getEnvAs parses a TASK_ prefixed env var as type T
func getEnvAs[T any](envKey string) (T, bool) {
	var zero T
	switch any(zero).(type) {
	case bool:
		if val, ok := env.GetTaskEnvBool(envKey); ok {
			return any(val).(T), true
		}
	case int:
		if val, ok := env.GetTaskEnvInt(envKey); ok {
			return any(val).(T), true
		}
	case time.Duration:
		if val, ok := env.GetTaskEnvDuration(envKey); ok {
			return any(val).(T), true
		}
	case string:
		if val, ok := env.GetTaskEnvString(envKey); ok {
			return any(val).(T), true
		}
	case []string:
		if val, ok := env.GetTaskEnvStringSlice(envKey); ok {
			return any(val).(T), true
		}
	}
	return zero, false
}
