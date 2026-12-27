package runner

import (
	"context"
	"errors"
	"fmt"

	"github.com/rhemvi/hcr/foundation/core"
)

// A versioned pointer to the owning run bridges the gaps between preparation terminals.
func (e *engine) PrepareService(ctx context.Context, id string) (bool, error) {
	key := terminalName(e.Root(), id)
	for {
		var owner string
		version, err := e.client.DocGet(ctx, key, &owner)
		if err != nil {
			return false, err
		}
		if owner != "" && owner != e.run {
			address, err := e.joinStartup(ctx, owner, id)
			if err != nil {
				return false, err
			}
			if address != "" {
				term, err := e.client.Get(ctx, address)
				if err != nil {
					return false, err
				}
				if !e.liveService(term, id) {
					return false, fmt.Errorf("%s stopped during startup", id)
				}
				e.reuse(id, term)
				return false, nil
			}
		}
		if _, err := e.client.DocSet(ctx, key, version, e.run); err != nil {
			if rpc, ok := errors.AsType[*core.RPCError](err); ok && rpc.Kind == "conflict" {
				continue
			}
			return false, err
		}
		break
	}
	terms, err := e.client.List(ctx, map[string]string{rootLabel: e.Root(), commandLabel: id, readyLabel: "1"})
	if err != nil {
		return false, err
	}
	for _, term := range terms {
		if e.liveService(term, id) {
			e.reuse(id, term)
			return false, nil
		}
	}
	return true, nil
}

func (e *engine) liveService(t core.Terminal, id string) bool {
	return t.State == "live" && owned(t) && t.Name == terminalName(e.Root(), id) && t.Labels[readyLabel] == "1"
}

func (e *engine) reuse(id string, term core.Terminal) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.reused == nil {
		e.reused = make(map[string]core.Terminal)
	}
	e.reused[id] = term
}

// Only callers that joined an in-flight startup inherit its failure. Later runs may retry.
func (e *engine) joinStartup(ctx context.Context, owner, id string) (string, error) {
	joined := false
	var w *watcher
	for {
		coordinators, err := e.client.List(ctx, map[string]string{roleLabel: coordinator, runLabel: owner, rootLabel: e.Root()})
		if err != nil {
			return "", err
		}
		active := len(coordinators) == 1 && coordinators[0].State == "live" && owned(coordinators[0])
		if !active && !joined {
			return "", nil
		}
		if w == nil {
			w = e.events.watch(coordinators[0].Address, owner)
			defer w.close()
			continue
		}
		var doc snapshot
		if _, err := e.client.DocGet(ctx, owner, &doc); err != nil {
			return "", err
		}
		step := doc.Tasks[id]
		switch step.State {
		case StatusReady:
			if joined {
				return step.Address, nil
			}
			return "", nil
		case "", StatusWaiting, StatusRunning, StatusStarting:
		default:
			active = false
		}
		if !active || doc.Done {
			if joined {
				return "", fmt.Errorf("shared startup of %s did not reach readiness: %s", id, step.State)
			}
			return "", nil
		}
		if !joined {
			e.update(id, progress{State: StatusWaiting, Detail: "Waiting for service startup", Joining: true})
			joined = true
		}
		if err := w.wait(ctx); err != nil {
			return "", err
		}
	}
}
