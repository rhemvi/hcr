package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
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
	if cmd.Deferred {
		t, err := e.spawn(ctx, cmd, deferred)
		if err != nil {
			return err
		}
		return e.follow(ctx, t, nil, cmd.Stdout)
	}
	term, err := e.spawn(ctx, cmd, application)
	if rpc, ok := errors.AsType[*core.RPCError](err); ok && rpc.Kind == "name_taken" {
		term, err = e.client.Get(ctx, terminalName(e.Root(), cmd.Task))
		if err == nil && (!owned(term) || term.Labels[rootLabel] != e.Root() || term.Labels[commandLabel] != cmd.Task || term.State != "live") {
			return fmt.Errorf("terminal name for %s is already in use", cmd.Task)
		}
	}
	if err != nil {
		return err
	}
	created := term.Labels[runLabel] == e.run
	if !created && !cmd.Final {
		return nil
	}
	if cmd.Ready != nil {
		e.update(cmd.Task, progress{State: "Starting", Address: term.Address, Detail: "Checking readiness"})
		err = e.awaitReady(ctx, term, cmd)
		if err == nil {
			if cmd.Direct {
				e.mu.Lock()
				e.doc.Foreground = term.Address
				e.mu.Unlock()
			}
			e.update(cmd.Task, progress{State: "Ready", Address: term.Address})
			return nil
		}
		if created {
			err = errors.Join(err, e.cleanup(term.Address))
		}
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			detail := fmt.Sprintf("Not ready after %s", cmd.Ready.Timeout)
			e.update(cmd.Task, progress{State: "Timed out", Address: term.Address, Detail: detail})
			return fmt.Errorf("%s: %s: %w", cmd.Task, detail, err)
		}
		return err
	}
	e.update(cmd.Task, progress{State: "Running", Address: term.Address})
	var input *os.File
	if cmd.Interactive {
		input = os.Stdin
	}
	err = e.follow(ctx, term, input, cmd.Stdout)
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

func (s *Service) wait(ctx context.Context, t core.Terminal) (core.Terminal, error) {
	for t.State == "live" {
		select {
		case <-ctx.Done():
			return t, ctx.Err()
		case <-time.After(75 * time.Millisecond):
		}
		var err error
		t, err = s.client.Get(ctx, t.Address)
		if err != nil {
			return t, err
		}
	}
	return t, exitError(t)
}

// Follow detaches the viewer without cancelling work unless the caller explicitly interrupts execution.
func (s *Service) Follow(ctx context.Context, t core.Terminal, input *os.File, out io.Writer) error {
	err := s.follow(ctx, t, input, out)
	if err == nil {
		var doc snapshot
		if _, err = s.client.DocGet(ctx, t.Name, &doc); err == nil && doc.Done && doc.Foreground != "" {
			var service core.Terminal
			service, err = s.client.Get(ctx, doc.Foreground)
			if err == nil {
				if !owned(service) || service.Address != doc.Foreground || service.Labels[rootLabel] != s.Root() {
					return fmt.Errorf("invalid foreground terminal %q", doc.Foreground)
				}
				err = s.follow(ctx, service, input, out)
			}
		}
	}
	if ctx.Err() != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		return errors.Join(ctx.Err(), s.Shutdown(cleanup, Shutdown{coordinators: []core.Terminal{t}}))
	}
	return err
}

func (s *Service) follow(ctx context.Context, t core.Terminal, input *os.File, out io.Writer) error {
	if t.State == "live" {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		var err error
		t, err = s.client.Get(ctx, t.Address)
		if err != nil {
			return err
		}
	}
	if t.State == "live" {
		if input == nil {
			out = core.Transcript(out)
		}
		err := s.client.Attach(ctx, t.Address, input, out)
		if err == nil {
			if input != nil {
				current, getErr := s.client.Get(ctx, t.Address)
				if getErr != nil {
					return getErr
				}
				if current.State == "live" {
					return nil
				}
				return exitError(current)
			}
			_, err = s.wait(ctx, t)
			return err
		}
		if rpc, ok := errors.AsType[*core.RPCError](err); !ok || rpc.Kind != "finished" {
			return err
		}
		t, err = s.client.Get(ctx, t.Address)
		if err != nil {
			return err
		}
	}
	text, err := s.client.Read(ctx, t.Address)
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
		_, err := e.wait(ctx, t)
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
		_, err = e.wait(ctx, t)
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
