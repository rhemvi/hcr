package runner

import (
	"context"

	"github.com/rhemvi/hcr/foundation/core"
)

// Only a service recheck may report on another run's terminal. Keep its original command log.
func serviceProgress(runs map[string]core.Terminal, current, other progress) progress {
	if newer(runs[other.run], runs[current.run]) {
		current, other = other, current
	}
	if len(current.Steps) == 0 {
		current.Steps, current.Omitted = other.Steps, other.Omitted
	}
	return current
}

// Keep concurrent runs separate until their task states and terminals have been paired.
func (s taskList) progress(ctx context.Context, runs map[string]core.Terminal, apps map[executionKey]core.Terminal, byAddress map[string]core.Terminal) (map[executionKey]progress, error) {
	s.history.mu.Lock()
	defer s.history.mu.Unlock()
	for run, revision := range s.history.seen {
		if t, ok := runs[run]; !ok || t.Labels[historyLabel] != revision {
			delete(s.history.seen, run)
		}
	}
	needed := make(map[string]bool)
	services := make(map[key]core.Terminal)
	for k, t := range apps {
		needed[k.run] = true
		if t.State == "live" && t.Labels[readyLabel] == "1" {
			services[k.key] = t
		}
	}
	metadata := make(map[executionKey]progress)
	index := func(id key, step progress) {
		k := executionKey{id, step.run}
		if service := byAddress[step.Address]; service.Labels[readyLabel] == "1" && service.Labels[rootLabel] == id.root && service.Labels[commandLabel] == id.id {
			k.run = service.Labels[runLabel]
			if old, ok := metadata[k]; ok && old.Address == step.Address {
				step = serviceProgress(runs, step, old)
			}
		}
		metadata[k] = step
	}
	for id, step := range s.history.finished {
		if _, ok := s.history.seen[step.run]; !ok {
			delete(s.history.finished, id)
		}
	}
	add := func(id key, step progress) {
		service := services[id]
		if service.Address != "" && step.Address == "" && step.run != service.Labels[runLabel] {
			return
		}
		if runs[step.run].State == "live" {
			index(id, step)
			return
		}
		old, ok := s.history.finished[id]
		if service.Address != "" && step.Address != service.Address {
			return
		}
		if ok && old.Address == step.Address && byAddress[step.Address].Labels[readyLabel] == "1" {
			step = serviceProgress(runs, step, old)
		} else if ok && service.Address == "" && !finishedLater(runs[step.run], runs[old.run]) {
			return
		}
		s.history.finished[id] = step
	}
	var remoteDocs map[string]*snapshot
	var readErr error
	if s.on != "" {
		remoteDocs, readErr = s.remoteDocuments(ctx, runs, needed)
	}
	for run, t := range runs {
		root := t.Labels[rootLabel]
		var doc snapshot
		if s.on != "" {
			if remoteDocs[run] == nil {
				continue
			}
			doc = *remoteDocs[run]
		} else {
			if _, seen := s.history.seen[run]; seen || t.State != "live" && root != s.root && !needed[run] {
				continue
			}
			if _, err := s.client.DocGet(ctx, run, &doc); err != nil {
				return nil, err
			}
		}
		target := key{root, t.Labels[targetLabel]}
		if target.id != "" && doc.Tasks[target.id].State == "" && apps[executionKey{target, run}].Address == "" {
			if t.State != "live" {
				add(target, progress{run: run, State: status(t), Detail: terminalDetail(t)})
			} else if !doc.Done {
				add(target, progress{run: run, State: StatusWaiting})
			}
		}
		for id, step := range doc.Tasks {
			if step.Joining {
				continue
			}
			k := executionKey{key{root, id}, run}
			step.run = run
			if !doc.Done && step.State == StatusRunning && apps[k].State != "live" {
				step.State, step.Address = StatusWaiting, ""
			}
			if !doc.Done && t.State != "live" && (step.State == StatusWaiting || step.State == StatusStarting) {
				step.State, step.Detail = StatusFailed, "Orchestrator interrupted"
			}
			add(k.key, step)
		}
		if t.State != "live" {
			s.history.seen[run] = t.Labels[historyLabel]
		}
	}
	for id, step := range s.history.finished {
		index(id, step)
	}
	return metadata, readErr
}
