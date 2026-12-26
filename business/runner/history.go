package runner

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/rhemvi/hcr/foundation/core"
)

type HistoryScope struct {
	Root, Task string
	All        bool
}

func (r Row) CanCleanHistory() bool {
	return r.Machine == "" && !r.Live && !r.Pending && r.Status != "Not started"
}

type runHistory struct {
	coordinator core.Terminal
	finished    []core.Terminal
	live        map[string]bool
}

func (h *runHistory) matches(task, id string) bool {
	return (task == "" || task == id) && !h.live[id]
}

func (s *Service) CleanHistory(ctx context.Context, scope HistoryScope) (bool, error) {
	records, err := s.records(ctx)
	if err != nil {
		return false, err
	}
	return s.cleanHistory(ctx, scope, records)
}

// A coordinator can publish Done before Core records the process exit.
func (s *Service) ShutdownAndClean(ctx context.Context, plan Shutdown) (bool, error) {
	if err := s.Shutdown(ctx, plan); err != nil {
		return false, err
	}
	stopping := make(map[string]bool, len(plan.terminals)+len(plan.coordinators))
	for _, t := range plan.terminals {
		stopping[t.Address] = true
	}
	for _, t := range plan.coordinators {
		stopping[t.Address] = true
	}
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var w *watcher
	for {
		records, err := s.records(wait)
		if err != nil {
			return false, err
		}
		pending := false
		for _, t := range records {
			if stopping[t.Address] && t.State == "live" {
				pending = true
				break
			}
		}
		if !pending {
			return s.cleanHistory(ctx, HistoryScope{All: true}, records)
		}
		if w == nil {
			w = s.listen(wait, map[string]string{managedLabel: "1"}).watch("*", "")
			defer w.close()
			continue
		}
		if err := w.wait(wait); err != nil {
			return false, fmt.Errorf("waiting for shutdown before clearing history: %w", err)
		}
	}
}

// A live coordinator can still read previous steps and rewrite its entire document.
func (s *Service) cleanHistory(ctx context.Context, scope HistoryScope, records []core.Terminal) (bool, error) {
	runs := make(map[key]*runHistory)
	for _, t := range records {
		root := t.Labels[rootLabel]
		if !scope.All && root != scope.Root {
			continue
		}
		k := key{root, t.Labels[runLabel]}
		h := runs[k]
		if h == nil {
			h = &runHistory{}
			runs[k] = h
		}
		switch {
		case t.Labels[roleLabel] == coordinator:
			h.coordinator = t
		case t.State == "finished":
			h.finished = append(h.finished, t)
		default:
			if h.live == nil {
				h.live = make(map[string]bool)
			}
			h.live[t.Labels[commandLabel]] = true
		}
	}
	cleaned := false
	for _, h := range runs {
		if h.coordinator.Address != "" {
			if h.coordinator.State != "finished" {
				continue
			}
			changed, err := s.cleanSnapshot(ctx, h, scope.Task)
			if err != nil {
				return cleaned, fmt.Errorf("clean history for %s: %w", h.coordinator.Address, err)
			}
			cleaned = cleaned || changed
		}
		for _, t := range h.finished {
			if !h.matches(scope.Task, t.Labels[commandLabel]) {
				continue
			}
			if err := s.client.Remove(ctx, t.Address); err != nil {
				return cleaned, fmt.Errorf("remove history for %s: %w", t.Address, err)
			}
			cleaned = true
		}
	}
	return cleaned, nil
}

func (s *Service) cleanSnapshot(ctx context.Context, h *runHistory, task string) (bool, error) {
	t := h.coordinator
	var doc snapshot
	version, err := s.client.DocGet(ctx, t.Name, &doc)
	if err != nil {
		return false, err
	}
	change := h.prune(doc.Tasks, task)
	if !change.updated {
		return false, nil
	}
	if change.remove {
		if version != 0 {
			if _, err := s.client.DocSet(ctx, t.Name, version, nil); err != nil {
				return false, err
			}
		}
		return true, s.client.Remove(ctx, t.Address)
	}
	version, err = s.client.DocSet(ctx, t.Name, version, doc)
	if err != nil {
		return false, err
	}
	labels := map[string]string{historyLabel: strconv.FormatUint(version, 10)}
	if change.clearTarget {
		labels[targetLabel] = ""
	}
	return true, s.client.Label(ctx, t.Address, labels)
}

type historyChange struct {
	updated, remove, clearTarget bool
}

// A dashboard-launched coordinator's target label is itself a fallback task result.
func (h *runHistory) prune(tasks map[string]progress, task string) historyChange {
	target := h.coordinator.Labels[targetLabel]
	change := historyChange{clearTarget: target != "" && h.matches(task, target)}
	before := len(tasks)
	for id := range tasks {
		if h.matches(task, id) {
			delete(tasks, id)
		}
	}
	change.remove = len(tasks) == 0 && len(h.live) == 0 && (target == "" || change.clearTarget)
	change.updated = len(tasks) < before || change.clearTarget || task == "" && change.remove
	return change
}
