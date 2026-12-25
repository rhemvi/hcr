package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/go-task/task/v3"
	"github.com/go-task/task/v3/taskfile/ast"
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
			e.update(cmd.Task, progress{State: "Failed", Detail: "Could not start command"}, commandStep{Announcement: cmd.Announcement})
			return err
		}
		created = term.Labels[runLabel] == e.run
	}
	var steps []commandStep
	if created {
		steps = []commandStep{{Announcement: cmd.Announcement, Address: term.Address, IgnoreError: cmd.IgnoreError}}
	}
	if cmd.Ready != nil {
		e.update(cmd.Task, progress{State: "Starting", Address: term.Address, Detail: "Checking readiness"}, steps...)
		err = e.awaitReady(ctx, term, cmd)
		if err == nil {
			e.update(cmd.Task, progress{State: "Ready", Address: term.Address})
			return nil
		}
		if created {
			err = errors.Join(err, e.cleanup(term.Address))
		}
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			detail := fmt.Sprintf("Readiness check timed out after %s", cmd.Ready.Timeout)
			if cmd.Ready.TCP != "" {
				detail += " · TCP " + cmd.Ready.TCP
			}
			e.update(cmd.Task, progress{State: "Timed out", Address: term.Address, Detail: detail})
			return fmt.Errorf("%s: %s: %w", cmd.Task, detail, err)
		}
		return err
	}
	e.update(cmd.Task, progress{State: "Running", Address: term.Address}, steps...)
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

func (e *engine) awaitReady(parent context.Context, t core.Terminal, cmd task.Command) error {
	ctx, cancel := context.WithTimeout(parent, cmd.Ready.Timeout)
	defer cancel()
	ended := make(chan error, 1)
	go func() {
		err := e.wait(ctx, t)
		if err == nil {
			err = errors.New("process exited before readiness")
		}
		ended <- err
		cancel()
	}()
	for {
		ok, err := e.check(ctx, t.Address, cmd)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			return err
		}
		if ok {
			current, err := e.client.Get(ctx, t.Address)
			if ctx.Err() != nil {
				break
			}
			if err != nil {
				return err
			}
			if current.State != "live" {
				return fmt.Errorf("%s exited before readiness", cmd.Task)
			}
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(cmd.Ready.Interval):
			continue
		}
		break
	}
	if err := context.Cause(ctx); err != context.Canceled || parent.Err() != nil {
		return err
	}
	return fmt.Errorf("%s ended before readiness: %w", cmd.Task, <-ended)
}

func (e *engine) check(ctx context.Context, address string, cmd task.Command) (bool, error) {
	r := cmd.Ready
	switch {
	case r.Started:
		return true, nil
	case r.TCP != "":
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", r.TCP)
		if err != nil {
			return false, nil
		}
		conn.Close()
		return true, nil
	case r.HTTP != "":
		return httpReady(ctx, r)
	case r.Log != "":
		text, err := e.client.Read(ctx, address)
		return strings.Contains(text, r.Log), err
	case r.Cmd != "":
		cmd.Script = r.Cmd
		t, err := e.spawn(ctx, cmd, probe)
		if err != nil {
			return false, err
		}
		err = e.wait(ctx, t)
		if ctx.Err() != nil {
			return false, errors.Join(ctx.Err(), e.cleanup(t.Address))
		}
		if _, failed := errors.AsType[interp.ExitStatus](err); failed {
			return false, nil
		}
		return err == nil, err
	default:
		return false, errors.New("no readiness strategy configured")
	}
}

func httpReady(ctx context.Context, r *ast.Ready) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.HTTP, nil)
	if err != nil {
		return false, err
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return false, nil
	}
	resp.Body.Close()
	return resp.StatusCode == r.Status, nil
}
