package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestQAReadinessProbes(t *testing.T) {
	if os.Getenv("HCR_LIVE_QA") != "1" {
		t.Skip("run task go:qa for isolated Herdr Core tests")
	}
	q := startQACore(t, qaBinary(t))
	t.Run("noisy-service", func(t *testing.T) {
		s := q.project(t, `  service:
    cmds: ['echo started >> trace; sleep 0.1; echo accepting-connections; seq 600; sleep 30']
    ready: {log: accepting-connections, interval: 500ms, timeout: 3s}
  client: {deps: [service], cmds: ['echo client >> trace']}
`)
		q.wait(t, qaLaunch(t, s, "client"), true)
		first := qaRow(t, s, "service", "Ready")
		tail, err := q.client.Read(t.Context(), first.Address)
		if err != nil || strings.Contains(tail, "accepting-connections") || !strings.Contains(tail, "600") {
			t.Fatalf("expected marker outside short tail, got %q: %v", tail, err)
		}
		q.wait(t, qaLaunch(t, s, "client"), true)
		if row := qaRow(t, s, "service", "Ready"); !row.Live || row.Address != first.Address {
			t.Fatalf("service not reused: %+v", row)
		}
		qaTrace(t, s.Root(), "started", "client", "client")
	})
	t.Run("reused-http-timeout", func(t *testing.T) {
		var stalled atomic.Bool
		canceled := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !stalled.Load() {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			<-r.Context().Done()
			close(canceled)
		}))
		defer srv.Close()
		defer srv.CloseClientConnections()
		s := q.project(t, `  service:
    cmds: ['echo started >> trace; sleep 30']
    ready: {http: '`+srv.URL+`', status: 204, interval: 50ms, timeout: 1s}
  client: {deps: [service], cmds: ['true']}
`)
		q.wait(t, qaLaunch(t, s, "client"), true)
		first := qaRow(t, s, "service", "Ready")
		stalled.Store(true)
		q.wait(t, qaLaunch(t, s, "client"), false)
		select {
		case <-canceled:
		case <-time.After(time.Second):
			t.Fatal("timeout left the HTTP request open")
		}
		row := qaRow(t, s, "service", "Running")
		if !row.Live || row.Address != first.Address || !strings.Contains(row.Detail, "deadline exceeded") {
			t.Fatalf("recheck stopped service or lost timeout cause: %+v", row)
		}
		qaTrace(t, s.Root(), "started")
	})
	t.Run("network-timeouts", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()
		closed := httptest.NewServer(http.NotFoundHandler())
		address := closed.Listener.Addr().String()
		closed.Close()
		s := q.project(t, `  web:
    cmds: ['sleep 30']
    ready: {http: '`+srv.URL+`', status: 204, interval: 50ms, timeout: 500ms}
  db:
    cmds: ['sleep 30']
    ready: {tcp: '`+address+`', interval: 50ms, timeout: 500ms}
  client: {deps: [web], cmds: ['exit 1']}
`)
		q.wait(t, qaLaunch(t, s, "client"), false)
		web := qaRow(t, s, "web", "Timed out")
		client := qaRow(t, s, "client", "Blocked")
		if web.Live || !strings.Contains(web.Detail, "503") || !strings.Contains(web.Detail, "204") || !strings.Contains(client.Detail, "503") {
			t.Fatalf("HTTP failure not explained: service=%+v client=%+v", web, client)
		}
		q.wait(t, qaLaunch(t, s, "db"), false)
		db := qaRow(t, s, "db", "Timed out")
		if db.Live || !strings.Contains(db.Detail, address) || !strings.Contains(db.Detail, "refused") {
			t.Fatalf("TCP failure not explained: %+v", db)
		}
	})
}
