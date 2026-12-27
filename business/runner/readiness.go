package runner

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-task/task/v3"
	"github.com/go-task/task/v3/taskfile/ast"
	"github.com/rhemvi/hcr/foundation/core"
	"mvdan.cc/sh/v3/interp"
)

var errReadinessTimeout = fmt.Errorf("readiness: %w", context.DeadlineExceeded)

type readinessProbe struct {
	engine *engine
	cmd    task.Command
	last   error
}

func (p *readinessProbe) awaitReady(parent context.Context, t core.Terminal) error {
	r := p.cmd.Ready
	deadline, stop := context.WithTimeoutCause(parent, r.Timeout, errReadinessTimeout)
	defer stop()
	ctx, cancel := context.WithCancelCause(deadline)
	defer cancel(nil)
	go func() {
		err := p.engine.wait(ctx, t)
		if err == nil {
			err = errors.New("process exited before readiness")
		}
		cancel(fmt.Errorf("%s ended before readiness: %w", p.cmd.Task, err))
	}()
	for ctx.Err() == nil {
		ok, err := p.check(ctx, t.Address)
		if err != nil {
			if ctx.Err() != nil {
				return errors.Join(context.Cause(ctx), err)
			}
			return err
		}
		if ok {
			current, err := p.engine.client.Get(ctx, t.Address)
			if ctx.Err() != nil {
				break
			}
			if err != nil {
				return err
			}
			if current.State != "live" {
				return fmt.Errorf("%s exited before readiness", p.cmd.Task)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(r.Interval):
		}
	}
	return context.Cause(ctx)
}

func (p *readinessProbe) check(ctx context.Context, address string) (bool, error) {
	r := p.cmd.Ready
	switch {
	case r.Started:
		return true, nil
	case r.TCP != "":
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", r.TCP)
		if err == nil {
			conn.Close()
		}
		return p.networkReady(ctx, err), nil
	case r.HTTP != "":
		return p.networkReady(ctx, httpReady(ctx, r)), nil
	case r.Log != "":
		text, err := p.engine.client.ReadHistory(ctx, address)
		return strings.Contains(text, r.Log), err
	case r.Cmd != "":
		cmd := p.cmd
		cmd.Script = r.Cmd
		t, err := p.engine.spawn(ctx, cmd, probe)
		if err != nil {
			return false, err
		}
		err = p.engine.wait(ctx, t)
		if ctx.Err() != nil {
			return false, p.engine.cleanup(t.Address)
		}
		if _, failed := errors.AsType[interp.ExitStatus](err); failed {
			return false, nil
		}
		return err == nil, err
	default:
		return false, errors.New("no readiness strategy configured")
	}
}

// A final request interrupted by the deadline must not hide a completed attempt.
func (p *readinessProbe) networkReady(ctx context.Context, err error) bool {
	if p.last == nil || ctx.Err() == nil {
		p.last = err
	}
	return err == nil
}

func (p *readinessProbe) timeoutDetail() string {
	r := p.cmd.Ready
	detail := fmt.Sprintf("Readiness check timed out after %s", r.Timeout)
	switch {
	case r.TCP != "":
		detail += " · TCP " + r.TCP
		if op, ok := errors.AsType[*net.OpError](p.last); ok {
			return detail + ": " + op.Err.Error()
		}
	case r.HTTP != "":
		detail += " · HTTP"
	}
	if p.last != nil {
		detail += ": " + p.last.Error()
	}
	return detail
}

func httpReady(ctx context.Context, r *ast.Ready) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.HTTP, nil)
	if err != nil {
		return err
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		if requestErr, ok := errors.AsType[*url.Error](err); ok {
			return requestErr.Err
		}
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != r.Status {
		return fmt.Errorf("got %d, expected %d", resp.StatusCode, r.Status)
	}
	return nil
}
