package runner

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rhemvi/hcr/foundation/core"
)

func TestEventRouting(t *testing.T) {
	stream := eventStream{watchers: make(map[*watcher]struct{})}
	terminal := stream.watch("t1", "")
	document := stream.watch("", "run")
	joined := stream.watch("t1", "run")
	shutdown := stream.watch("*", "")
	other := stream.watch("t2", "other")
	check := func(want ...*watcher) {
		t.Helper()
		for _, w := range want {
			select {
			case <-w.changes:
			default:
				t.Fatalf("missing update for %s/%s", w.terminal, w.document)
			}
		}
		for w := range stream.watchers {
			if len(w.changes) > 0 {
				t.Fatalf("spurious update for %s/%s", w.terminal, w.document)
			}
		}
	}
	stream.notify(core.Event{Type: "status", Terminal: "t1"})
	check()
	for _, kind := range []string{"finished", "removed", "lost", "restarted"} {
		stream.notify(core.Event{Type: kind, Terminal: "t1"})
		check(terminal, joined, shutdown)
	}
	doc := core.Event{Type: "doc"}
	doc.Data.Name = "run"
	doc.Data.Version = 22
	stream.notify(doc)
	if version := <-document.changes; version != 22 {
		t.Fatalf("version=%d", version)
	}
	check(joined)
	stream.notify(core.Event{Type: "snapshot"})
	for range 1000 {
		stream.notify(doc)
	}
	if version := <-document.changes; version != 0 {
		t.Fatal("coalescing lost forced resync")
	}
	check(terminal, joined, shutdown, other)
	joined.close()
	stream.notify(core.Event{Type: "snapshot"})
	check(terminal, document, shutdown, other)
	if len(joined.changes) != 0 {
		t.Fatal("unregistered watcher still active")
	}
}

func TestEventWaitFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stream := eventStream{watchers: make(map[*watcher]struct{})}
		w := stream.watch("t1", "")
		defer w.close()
		start := time.Now()
		stream.notify(core.Event{Type: "finished", Terminal: "t1"})
		if err := w.wait(t.Context()); err != nil || time.Since(start) != 0 {
			t.Fatal("event before wait was missed")
		}
		if err := w.wait(t.Context()); err != nil || time.Since(start) != reconcileInterval {
			t.Fatal("missing fallback read")
		}
		ctx, cancel := context.WithCancelCause(t.Context())
		cause := errors.New("stop waiting")
		cancel(cause)
		if err := w.wait(ctx); !errors.Is(err, cause) {
			t.Fatal(err)
		}
	})
}

func TestConcurrentEventWaiters(t *testing.T) {
	stream := eventStream{watchers: make(map[*watcher]struct{})}
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			for range 100 {
				w := stream.watch("t1", "")
				stream.notify(core.Event{Type: "finished", Terminal: "t1"})
				if err := w.wait(t.Context()); err != nil {
					t.Error(err)
				}
				w.close()
			}
		})
	}
	group.Wait()
	if len(stream.watchers) != 0 {
		t.Fatal("leaked event waiters")
	}
}

func TestCancellationWakeups(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := engine{version: 7}
		stream := eventStream{watchers: make(map[*watcher]struct{})}
		w := stream.watch("", "run")
		defer w.close()
		event := core.Event{Type: "doc"}
		event.Data.Name = "run"
		event.Data.Version = 7
		stream.notify(event)
		start := time.Now()
		go func() {
			time.Sleep(50 * time.Millisecond)
			event.Data.Version = 8
			stream.notify(event)
		}()
		e.waitForExternalWrite(t.Context(), w)
		if elapsed := time.Since(start); elapsed != 50*time.Millisecond {
			t.Fatalf("expected only the external write to wake cancellation: %v", elapsed)
		}
		start = time.Now()
		stream.notify(core.Event{Type: "snapshot"})
		e.waitForExternalWrite(t.Context(), w)
		if time.Since(start) != 0 {
			t.Fatal("missed snapshot")
		}
		e.waitForExternalWrite(t.Context(), w)
		if time.Since(start) != time.Second {
			t.Fatal("missing cancellation fallback")
		}
	})
}
