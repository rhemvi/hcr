package runner

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/rhemvi/hcr/foundation/core"
)

const (
	reconcileInterval = 2 * time.Second
	reconnectInterval = 150 * time.Millisecond
)

type eventStream struct {
	mu       sync.Mutex
	watchers map[*watcher]struct{}
}

type watcher struct {
	terminal, document string
	changes            chan uint64
	stream             *eventStream
}

// Register before reading Core so changes during the read remain pending.
func (s *eventStream) watch(terminal, document string) *watcher {
	w := &watcher{terminal: terminal, document: document, changes: make(chan uint64, 1), stream: s}
	s.mu.Lock()
	s.watchers[w] = struct{}{}
	s.mu.Unlock()
	return w
}

func (w *watcher) close() {
	w.stream.mu.Lock()
	delete(w.stream.watchers, w)
	w.stream.mu.Unlock()
}

// A snapshot, missed notification or coalesced burst requires an unconditional read.
func (s *eventStream) notify(event core.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for w := range s.watchers {
		var version uint64
		switch event.Type {
		case "snapshot":
		case "doc":
			if w.document == "" || w.document != event.Data.Name {
				continue
			}
			version = event.Data.Version
		case "finished", "removed", "lost", "restarted":
			if w.terminal == "" || w.terminal != event.Terminal && w.terminal != "*" {
				continue
			}
		default:
			continue
		}
		select {
		case <-w.changes:
			version = 0
		default:
		}
		w.changes <- version
	}
}

func (w *watcher) wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-w.changes:
	case <-time.After(reconcileInterval):
	}
	return nil
}

// Share a single subscription across the operation. Reconcile during outages and on reconnect.
func (s *Service) listen(ctx context.Context, labels map[string]string, docs ...string) *eventStream {
	return s.listenOn(ctx, "", labels, docs...)
}

func (s *Service) listenOn(ctx context.Context, machine string, labels map[string]string, docs ...string) *eventStream {
	stream := &eventStream{watchers: make(map[*watcher]struct{})}
	go func() {
		for ctx.Err() == nil {
			_ = s.client.SubscribeEvents(ctx, labels, docs, func(event core.Event) {
				if event.Type == "snapshot" || event.Machine == machine && !strings.Contains(event.Terminal, "/") {
					stream.notify(event)
				}
			})
			if ctx.Err() != nil {
				return
			}
			stream.notify(core.Event{Type: "snapshot"})
			select {
			case <-ctx.Done():
				return
			case <-time.After(reconnectInterval):
			}
		}
	}()
	return stream
}
