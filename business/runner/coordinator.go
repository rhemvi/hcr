package runner

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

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
	Tasks      map[string]progress `json:"tasks"`
	Done       bool                `json:"done,omitempty"`
	Cancel     bool                `json:"cancel,omitempty"`
	Foreground string              `json:"foreground,omitempty"`
}

type progress struct {
	State   string `json:"state"`
	Address string `json:"address,omitempty"`
	Detail  string `json:"detail,omitempty"`
	run     string
}

type engine struct {
	*Service
	run     string
	ctx     context.Context
	cancel  context.CancelCauseFunc
	mu      sync.Mutex
	doc     snapshot
	version uint64
}

func (s *Service) Launch(ctx context.Context, args []string) (core.Terminal, error) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return core.Terminal{}, err
	}
	run := fmt.Sprintf("hcr-run-%x", nonce)
	in := s.project.Invocation
	in.Args = args
	data, err := json.Marshal(request{Run: run, Invocation: in, StdinTaskfile: s.project.StdinTaskfile})
	if err != nil {
		return core.Terminal{}, err
	}
	path, ok := os.LookupEnv("PATH")
	if !ok {
		path = "/usr/local/bin:/usr/bin:/bin"
	}
	terminal, err := s.client.Run(ctx, core.RunParams{Argv: []string{s.binary, "__coordinate"}, CWD: s.Root(), Name: run, Labels: labels(s.Root(), run, coordinator, run), Env: map[string]string{"PATH": path, "HC_SOCKET": s.client.Socket, payload: string(data)}})
	if err != nil {
		return terminal, fmt.Errorf("start coordinator on %s: %w; check hc server start", s.client.Socket, err)
	}
	return terminal, nil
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
	go e.watchCancellation(watchCtx)
	opts := taskcli.Options{Engine: e}
	if req.StdinTaskfile != nil {
		opts.Stdin = strings.NewReader(*req.StdinTaskfile)
	}
	err := req.Invocation.Run(ctx, opts)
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
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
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
		}
	}
}

func (e *engine) update(id string, p progress) {
	e.mu.Lock()
	defer e.mu.Unlock()
	prior := e.doc.Tasks[id]
	if p.Address == "" && p.State != "Waiting" {
		p.Address = prior.Address
	}
	if prior.State == "Timed out" || prior.State == "Ready" && p.State == "Completed" {
		return
	}
	if prior.State == "Starting" && p.State == "Failed" {
		p.Detail = "Exited before readiness"
	}
	if prior.State == "Waiting" && p.State == "Blocked" {
		p.Detail = "Blocked by " + strings.TrimPrefix(prior.Detail, "Waiting for ")
	}
	if prior == p {
		return
	}
	e.doc.Tasks[id] = p
	if err := e.publish(e.ctx); err != nil {
		e.cancel(err)
	}
}

func (e *engine) State(name, state, detail string) {
	switch state {
	case "waiting":
		e.update(name, progress{State: "Waiting", Detail: "Waiting for " + detail})
	case "blocked":
		e.update(name, progress{State: "Blocked", Detail: "Dependency failed"})
	case "stopped":
		e.update(name, progress{State: "Stopped"})
	case "completed":
		e.update(name, progress{State: "Completed"})
	case "failed":
		e.update(name, progress{State: "Failed", Detail: "Task failed"})
	}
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
	term, err := e.client.Run(ctx, core.RunParams{Argv: []string{e.binary, "__shell"}, CWD: cmd.Dir, Env: env, Name: name, Labels: labels(e.Root(), cmd.Task, role, e.run)})
	if err != nil && ctx.Err() != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if late, getErr := e.client.Get(cleanup, name); getErr == nil && owned(late) && late.Labels[runLabel] == e.run && late.State == "live" {
			err = errors.Join(err, e.client.Kill(cleanup, late.Address))
		}
	}
	return term, err
}
