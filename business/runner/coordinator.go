package runner

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/go-task/task/v3"
	taskcli "github.com/go-task/task/v3/cli"
	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/foundation/core"
	"mvdan.cc/sh/v3/interp"
)

const payload = "HCR_EXECUTION"

type request struct {
	Run           string
	Invocation    taskcli.Invocation
	StdinTaskfile *string `json:",omitempty"`
}

type snapshot struct {
	Tasks  map[string]progress `json:"tasks"`
	Done   bool                `json:"done,omitempty"`
	Cancel bool                `json:"cancel,omitempty"`
}

type commandStep struct {
	Announcement string `json:"announcement,omitempty"`
	Address      string `json:"address,omitempty"`
	IgnoreError  bool   `json:"ignore_error,omitempty"`
}

type progress struct {
	State   Status        `json:"state"`
	Address string        `json:"address,omitempty"`
	Detail  string        `json:"detail,omitempty"`
	Steps   []commandStep `json:"steps,omitempty"`
	Omitted bool          `json:"omitted,omitempty"`
	Joining bool          `json:"joining,omitempty"`
	run     string
	failure string
}

type engine struct {
	*Service
	events    *eventStream
	run       string
	ctx       context.Context
	cancel    context.CancelCauseFunc
	mu        sync.Mutex
	doc       snapshot
	version   uint64
	stepBytes int
	sequence  atomic.Uint64
	running   map[string]int
	reused    map[string]core.Terminal
}

func (s *Service) Launch(ctx context.Context, args []string) (Submission, error) {
	in := s.project.Invocation
	in.Args = args
	target, err := s.project.ValidateTargets(ctx, &in)
	if err != nil {
		return Submission{}, interp.ExitStatus(in.Report(err))
	}
	return s.launch(ctx, args, target)
}

func (s *Service) launch(ctx context.Context, args []string, target project.Target) (Submission, error) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return Submission{}, err
	}
	run := fmt.Sprintf("hcr-run-%x", nonce)
	in := s.project.Invocation
	in.Args = args
	data, err := json.Marshal(request{Run: run, Invocation: in, StdinTaskfile: s.project.StdinTaskfile})
	if err != nil {
		return Submission{}, err
	}
	path, ok := os.LookupEnv("PATH")
	if !ok {
		path = "/usr/local/bin:/usr/bin:/bin"
	}
	runLabels := labels(s.Root(), run, coordinator, run)
	if target.Name != "" {
		runLabels[targetLabel] = target.Name
	}
	terminal, err := s.client.Run(ctx, core.RunParams{Argv: []string{s.binary, "__coordinate"}, CWD: s.Root(), Name: run, Labels: runLabels, Env: map[string]string{"PATH": path, "HC_SOCKET": s.client.Socket, payload: string(data)}})
	if err != nil {
		return Submission{}, fmt.Errorf("start coordinator on %s: %w; check hc server start", s.client.Socket, err)
	}
	return Submission{Name: terminal.Name, Address: terminal.Address, WatchIgnored: target.WatchIgnored}, nil
}

func unpack(dst any) error {
	if os.Getenv("HC_TERMINAL_ID") == "" {
		return errors.New("HCR worker requires a Core terminal")
	}
	data := os.Getenv(payload)
	if err := os.Unsetenv(payload); err != nil {
		return err
	}
	return json.Unmarshal([]byte(data), dst)
}

func Shell(ctx context.Context) error {
	var cmd task.Command
	if err := unpack(&cmd); err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return task.RunShell(ctx, cmd, os.Stdin)
}

func Coordinate(parent context.Context, client core.Client, binary string) error {
	var req request
	if err := unpack(&req); err != nil {
		return err
	}
	s := New(project.Project{Root: req.Invocation.Dir}, client, binary)
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	e := &engine{Service: s, run: req.Run, ctx: ctx, cancel: cancel, doc: snapshot{Tasks: map[string]progress{}}}
	if err := e.publish(ctx); err != nil {
		return err
	}
	watchCtx, stop := context.WithCancel(ctx)
	defer stop()
	e.events = s.listen(watchCtx, map[string]string{managedLabel: "1", rootLabel: s.Root()}, "hcr-run-*")
	go e.watchCancellation(watchCtx)
	opts := taskcli.Options{Engine: e}
	if req.StdinTaskfile != nil {
		opts.Stdin = strings.NewReader(*req.StdinTaskfile)
	}
	err := project.RunManaged(ctx, &req.Invocation, opts)
	stop()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.doc.Done = true
	cleanup, finish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finish()
	if writeErr := e.publish(cleanup); writeErr != nil {
		return writeErr
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err != nil {
		return interp.ExitStatus(req.Invocation.Report(err))
	}
	return nil
}

func (e *engine) publish(ctx context.Context) error {
	version, err := e.client.DocSet(ctx, e.run, e.version, e.doc)
	if rpc, ok := errors.AsType[*core.RPCError](err); ok && rpc.Kind == "conflict" {
		var other snapshot
		version, err = e.client.DocGet(ctx, e.run, &other)
		if err == nil && other.Cancel {
			e.cancel(context.Canceled)
			e.doc.Cancel = true
			version, err = e.client.DocSet(ctx, e.run, version, e.doc)
		} else if err == nil {
			return errors.New("unexpected concurrent coordinator writer")
		}
	}
	if err != nil {
		return fmt.Errorf("publish execution state: %w", err)
	}
	e.version = version
	return nil
}

func (e *engine) watchCancellation(ctx context.Context) {
	w := e.events.watch("", e.run)
	defer w.close()
	for ctx.Err() == nil {
		var request struct {
			Cancel bool `json:"cancel"`
		}
		if _, err := e.client.DocGet(ctx, e.run, &request); err != nil {
			if ctx.Err() == nil {
				e.cancel(err)
			}
			return
		}
		if request.Cancel {
			e.cancel(context.Canceled)
			return
		}
		e.waitForExternalWrite(ctx, w)
	}
}

// Ignore our own progress writes. Recheck even on a silent stream before cancelRun times out.
func (e *engine) waitForExternalWrite(ctx context.Context, w *watcher) {
	timeout := time.NewTimer(time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timeout.C:
			return
		case version := <-w.changes:
			if version == 0 {
				return
			}
			e.mu.Lock()
			published := e.version
			e.mu.Unlock()
			if version > published {
				return
			}
		}
	}
}

func bounded(text string) string {
	if len(text) <= 2048 {
		return text
	}
	end := 2048
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "…"
}

func (step commandStep) size() int {
	return 64 + 6*(len(step.Announcement)+len(step.Address))
}

// Reserve room for task states within Core's 1 MiB document, even with JSON escaping.
func (e *engine) trimSteps() {
	for e.stepBytes > 768<<10 {
		var longest string
		for id, p := range e.doc.Tasks {
			if len(p.Steps) > len(e.doc.Tasks[longest].Steps) {
				longest = id
			}
		}
		p := e.doc.Tasks[longest]
		e.stepBytes -= p.Steps[0].size()
		p.Steps, p.Omitted = p.Steps[1:], true
		e.doc.Tasks[longest] = p
	}
}

func (e *engine) update(id string, p progress, steps ...commandStep) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.record(id, p, steps...) {
		return
	}
	if err := e.publish(e.ctx); err != nil {
		e.cancel(err)
	}
}

func (e *engine) record(id string, p progress, steps ...commandStep) bool {
	prior := e.doc.Tasks[id]
	if len(steps) == 0 && e.running[id] > 0 {
		switch p.State {
		case StatusFailed:
			prior.failure = p.Detail
			e.doc.Tasks[id] = prior
			return false
		case StatusCompleted, StatusStopped, StatusWaiting, StatusUpToDate:
			return false
		}
	}
	continuing := prior.State == StatusRunning || prior.State == StatusWaiting
	newExecution := !continuing && (p.State == StatusWaiting || len(steps) != 0 && p.State != "" && e.running[id] <= 1)
	if p.State == StatusUpToDate || newExecution {
		for _, step := range prior.Steps {
			e.stepBytes -= step.size()
		}
		prior = progress{}
	}
	if p.State == "" {
		p = prior
	}
	p.failure = prior.failure
	if (p.State == StatusCompleted || p.State == StatusStopped) && prior.failure != "" {
		p.State, p.Detail = StatusFailed, prior.failure
	}
	if p.Address == "" && p.State != StatusWaiting {
		p.Address = prior.Address
	}
	if len(steps) == 0 {
		switch prior.State {
		case StatusTimedOut:
			return false
		case StatusReady:
			if p.State == StatusCompleted {
				return false
			}
		case StatusFailed:
			if p.State == StatusFailed || p.State == StatusCompleted || p.State == StatusStopped {
				return false
			}
		}
	}
	if prior.State == StatusStarting && p.State == StatusFailed {
		p.Detail = "Exited before readiness"
	}
	if p.State == StatusBlocked {
		dependency := p.Detail
		if dependency == "" {
			dependency = strings.TrimPrefix(prior.Detail, "Waiting for ")
		}
		p.Detail = "Blocked by " + dependency
		if cause := e.doc.Tasks[dependency]; cause.Detail != "" {
			p.Detail += ": " + cause.Detail
		}
	}
	p.Detail = bounded(p.Detail)
	p.Steps, p.Omitted = prior.Steps, prior.Omitted
	for _, step := range steps {
		step.Announcement = bounded(step.Announcement)
		if len(p.Steps) == 64 {
			e.stepBytes -= p.Steps[0].size()
			p.Steps, p.Omitted = p.Steps[1:], true
		}
		p.Steps = append(p.Steps, step)
		e.stepBytes += step.size()
	}
	e.doc.Tasks[id] = p
	e.trimSteps()
	return true
}

func (e *engine) State(name, state, detail string) {
	switch state {
	case "waiting":
		e.update(name, progress{State: StatusWaiting, Detail: "Waiting for " + detail})
	case "blocked":
		e.update(name, progress{State: StatusBlocked, Detail: detail})
	case "stopped":
		e.update(name, progress{State: StatusStopped})
	case "up-to-date":
		e.update(name, progress{State: StatusUpToDate, Detail: detail})
	case "completed":
		e.update(name, progress{State: StatusCompleted})
	case "failed":
		e.update(name, progress{State: StatusFailed, Detail: detail})
	}
}

// Task has already applied its run policy. Give overlapping commands their own Core names.
func (e *engine) assignInstance(params *core.RunParams) {
	instance := strconv.FormatUint(e.sequence.Add(1), 10)
	params.Labels[instanceLabel] = instance
	params.Name = auxiliaryName(e.Root(), e.run, params.Labels[roleLabel], params.Labels[commandLabel]+"\x00"+instance)
}

func (e *engine) spawn(ctx context.Context, cmd task.Command, role string) (core.Terminal, error) {
	name := terminalName(e.Root(), cmd.Task)
	if role != application {
		name = auxiliaryName(e.Root(), e.run, role, cmd.Task)
	}
	env := map[string]string{}
	for _, v := range cmd.Env {
		key, value, ok := strings.Cut(v, "=")
		if !ok || strings.HasPrefix(key, "HC_") || key == "PWD" {
			continue
		}
		if current, exists := os.LookupEnv(key); !exists || value != current || key == "PATH" {
			env[key] = value
		}
	}
	if _, ok := env["PATH"]; !ok {
		env["PATH"] = os.Getenv("PATH")
	}
	ready := cmd.Ready != nil
	cmd.Env = nil
	cmd.Ready = nil
	data, err := json.Marshal(cmd)
	if err != nil {
		return core.Terminal{}, err
	}
	env[payload] = string(data)
	if err := ctx.Err(); err != nil {
		return core.Terminal{}, err
	}
	params := core.RunParams{Argv: []string{e.binary, "__shell"}, CWD: cmd.Dir, Env: env, Name: name, Labels: labels(e.Root(), cmd.Task, role, e.run)}
	if role == application && ready {
		params.Labels[readyLabel] = "1"
	}
	term, err := e.client.Run(ctx, params)
	if rpc, ok := errors.AsType[*core.RPCError](err); ok && rpc.Kind == "name_taken" && role != probe {
		if role == application && ready {
			current, getErr := e.client.Get(ctx, name)
			if getErr != nil {
				return core.Terminal{}, getErr
			}
			if owned(current) && current.Labels[rootLabel] == e.Root() && current.Labels[commandLabel] == cmd.Task &&
				current.State == "live" && current.Labels[readyLabel] == "1" {
				return current, nil
			}
			return core.Terminal{}, fmt.Errorf("terminal name for %s is already in use", cmd.Task)
		}
		e.assignInstance(&params)
		term, err = e.client.Run(ctx, params)
	}
	if err != nil && ctx.Err() != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if late, getErr := e.client.Get(cleanup, params.Name); getErr == nil && owned(late) && late.Labels[runLabel] == e.run && late.State == "live" {
			err = errors.Join(err, e.client.Kill(cleanup, late.Address))
		}
	}
	return term, err
}
