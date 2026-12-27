package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/go-task/task/v3"
	"github.com/rhemvi/hcr/foundation/core"
	"mvdan.cc/sh/v3/interp"
)

func (e *engine) Execute(ctx context.Context, cmd task.Command) error {
	if err := e.ctx.Err(); err != nil {
		return context.Cause(e.ctx)
	}
	e.mu.Lock()
	if e.running == nil {
		e.running = make(map[string]int)
	}
	e.running[cmd.Task]++
	var term core.Terminal
	if cmd.Ready != nil {
		term = e.reused[cmd.Task]
		delete(e.reused, cmd.Task)
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.running[cmd.Task]--
		e.mu.Unlock()
	}()
	if cmd.Deferred {
		t, err := e.spawn(ctx, cmd, deferred)
		e.update(cmd.Task, progress{}, commandStep{Announcement: cmd.Announcement, Address: t.Address, IgnoreError: cmd.IgnoreError})
		if err != nil {
			return err
		}
		return e.follow(ctx, t, cmd.Stdout)
	}
	var err error
	created := term.Address == ""
	if created {
		term, err = e.spawn(ctx, cmd, application)
		if err != nil {
			e.update(cmd.Task, progress{State: StatusFailed, Detail: "Could not start command"}, commandStep{Announcement: cmd.Announcement})
			return err
		}
		created = term.Labels[runLabel] == e.run
	}
	var steps []commandStep
	if created {
		steps = []commandStep{{Announcement: cmd.Announcement, Address: term.Address, IgnoreError: cmd.IgnoreError}}
	}
	if cmd.Ready != nil {
		e.update(cmd.Task, progress{State: StatusStarting, Address: term.Address, Detail: "Checking readiness"}, steps...)
		check := readinessProbe{engine: e, cmd: cmd}
		err = check.awaitReady(ctx, term)
		if err == nil {
			e.update(cmd.Task, progress{State: StatusReady, Address: term.Address})
			return nil
		}
		if created {
			err = errors.Join(err, e.cleanup(term.Address))
		}
		if errors.Is(err, errReadinessTimeout) && ctx.Err() == nil {
			detail := check.timeoutDetail()
			e.update(cmd.Task, progress{State: StatusTimedOut, Address: term.Address, Detail: detail})
			return fmt.Errorf("%s: %s: %w", cmd.Task, detail, err)
		}
		return err
	}
	e.update(cmd.Task, progress{State: StatusRunning, Address: term.Address}, steps...)
	err = e.follow(ctx, term, cmd.Stdout)
	if ctx.Err() != nil && created {
		return errors.Join(ctx.Err(), e.cleanup(term.Address))
	}
	return err
}

func (s *Service) cleanup(address string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return s.kill(ctx, address)
}

func exitError(t core.Terminal) error {
	if t.ExitCode != nil {
		if *t.ExitCode == 0 {
			return nil
		}
		return interp.ExitStatus(*t.ExitCode)
	}
	return fmt.Errorf("terminal %s ended: %s", t.Address, t.Reason)
}

func (e *engine) wait(ctx context.Context, t core.Terminal) error {
	if t.State != "live" {
		return exitError(t)
	}
	w := e.events.watch(t.Address, "")
	defer w.close()
	for {
		current, err := e.client.Get(ctx, t.Address)
		if err != nil {
			return err
		}
		if current.State != "live" {
			return exitError(current)
		}
		if err := w.wait(ctx); err != nil {
			return err
		}
	}
}

// The coordinator observes output; only explicit attachments take interactive control.
func (e *engine) follow(ctx context.Context, t core.Terminal, out io.Writer) error {
	if t.State == "live" {
		err := e.client.Attach(ctx, t.Address, nil, core.Transcript(out))
		if err == nil {
			return e.wait(ctx, t)
		}
		if rpc, ok := errors.AsType[*core.RPCError](err); !ok || rpc.Kind != "finished" {
			return err
		}
		t, err = e.client.Get(ctx, t.Address)
		if err != nil {
			return err
		}
	}
	text, err := e.client.Read(ctx, t.Address)
	if err != nil {
		return err
	}
	if text = strings.TrimRight(text, "\n"); text != "" {
		if _, err = fmt.Fprintln(out, text); err != nil {
			return err
		}
	}
	return exitError(t)
}
