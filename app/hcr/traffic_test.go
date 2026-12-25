package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rhemvi/hcr/foundation/core"
)

type rpcMeter struct {
	mu            sync.Mutex
	calls         map[string]int
	streams       map[net.Conn]bool
	silenceEvents bool
}

func (m *rpcMeter) counts() map[string]int {
	m.mu.Lock()
	defer m.mu.Unlock()
	calls := m.calls
	m.calls = make(map[string]int)
	return calls
}

// Count only the first JSON request, forwarding framed attachments and subscriptions unchanged.
func (m *rpcMeter) relay(in net.Conn, socket string) {
	defer in.Close()
	reader := bufio.NewReader(in)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return
	}
	var req struct{ Method string }
	if json.Unmarshal(line, &req) != nil {
		return
	}
	out, err := net.Dial("unix", socket)
	if err != nil {
		return
	}
	defer out.Close()
	m.mu.Lock()
	m.calls[req.Method]++
	silence := m.silenceEvents && req.Method == "events.subscribe"
	if req.Method == "events.subscribe" {
		m.streams[in] = true
		defer func() { m.mu.Lock(); delete(m.streams, in); m.mu.Unlock() }()
	}
	m.mu.Unlock()
	if _, err := out.Write(line); err != nil {
		return
	}
	go func() { _, _ = io.Copy(out, reader); out.Close() }()
	if silence {
		upstream := bufio.NewReader(out)
		snapshot, err := upstream.ReadBytes('\n')
		if err != nil {
			return
		}
		if _, err := in.Write(snapshot); err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, upstream)
		return
	}
	_, _ = io.Copy(in, out)
}

func (q qaCore) metered(t *testing.T) (qaCore, *rpcMeter) {
	socket := q.client.Socket
	path := filepath.Join(filepath.Dir(socket), "meter.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	meter := &rpcMeter{calls: make(map[string]int), streams: make(map[net.Conn]bool)}
	var workers sync.WaitGroup
	workers.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			workers.Go(func() { meter.relay(conn, socket) })
		}
	})
	t.Cleanup(func() { listener.Close(); workers.Wait() })
	q.client = core.Client{Socket: path}
	return q, meter
}

func (q qaCore) eventTraffic(t *testing.T) {
	measured, meter := q.metered(t)
	url, waiting, release := qaGate(t)
	defer release()
	s := measured.project(t, `  service:
    cmds: ['echo start >> trace; sleep 30']
    ready: {http: '`+url+`', interval: 100ms, timeout: 10s}
  first: {deps: [service], cmds: ['touch first']}
  second: {deps: [service], cmds: ['touch second']}
`)
	first := qaLaunch(t, s, "first")
	waiting()
	second := qaLaunch(t, s, "second")
	q.waitForStartupJoin(t, second)
	meter.waitStreams(t, 2)
	time.Sleep(150 * time.Millisecond)
	before := meter.counts()
	time.Sleep(4 * time.Second)
	idle := meter.counts()
	t.Logf("startup %v, idle RPCs in four seconds %v", before, idle)
	if before["events.subscribe"] != 2 {
		t.Fatalf("expected one subscription per coordinator: %v", before)
	}
	if idle["terminal.get"]+idle["terminal.list"]+idle["doc.get"] > 24 || idle["events.subscribe"] != 0 {
		t.Fatalf("excessive idle traffic: %v", idle)
	}
	meter.disconnect()
	meter.waitStreams(t, 2)
	if calls := meter.counts(); calls["events.subscribe"] != 2 {
		t.Fatalf("expected both subscribers to reconnect: %v", calls)
	}
	release()
	q.wait(t, first, true)
	q.wait(t, second, true)
	qaTrace(t, s.Root(), "start")
}

func (m *rpcMeter) disconnect() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for conn := range m.streams {
		conn.Close()
		delete(m.streams, conn)
	}
}

func (m *rpcMeter) waitStreams(t *testing.T, want int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for {
		m.mu.Lock()
		active := len(m.streams)
		m.mu.Unlock()
		if active == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("have %d active event subscriptions, want %d", active, want)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (q qaCore) eventExit(t *testing.T) {
	for _, mode := range []string{"normal", "silent"} {
		t.Run(mode, func(t *testing.T) {
			measured, meter := q.metered(t)
			meter.mu.Lock()
			meter.silenceEvents = mode == "silent"
			meter.mu.Unlock()
			url, waiting, release := qaGate(t)
			defer release()
			probe, checking, unblock := qaGate(t)
			defer unblock()
			s := measured.project(t, `  service:
    cmds: ['curl --noproxy "*" -fsS `+url+`']
    ready: {http: '`+probe+`', interval: 8s, timeout: 10s}
  client: {deps: [service], cmds: ['echo unexpected >> trace']}
`)
			run := qaLaunch(t, s, "client")
			waiting()
			checking()
			meter.waitStreams(t, 1)
			qaRow(t, s, "service", "Starting")
			start := time.Now()
			release()
			q.wait(t, run, false)
			elapsed := time.Since(start)
			t.Logf("exit detection and coordinator shutdown took %v", elapsed)
			if mode == "normal" && elapsed >= 1800*time.Millisecond || elapsed >= 4*time.Second {
				t.Fatalf("slow exit detection: %v", elapsed)
			}
			qaRow(t, s, "client", "Blocked")
		})
	}
}

func (q qaCore) eventShutdown(t *testing.T) {
	measured, meter := q.metered(t)
	url, waiting, release := qaGate(t)
	defer release()
	s := measured.project(t, `  first: {cmds: ['curl --noproxy "*" -fsS `+url+`']}
  second: {cmds: ['curl --noproxy "*" -fsS `+url+`']}
`)
	qaLaunch(t, s, "first")
	qaLaunch(t, s, "second")
	waiting()
	waiting()
	meter.waitStreams(t, 2)
	plan, err := s.Plan(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	meter.counts()
	cleaned, err := s.ShutdownAndClean(t.Context(), plan)
	if err != nil || !cleaned {
		t.Fatalf("cleaned=%v err=%v", cleaned, err)
	}
	meter.waitStreams(t, 0)
	if calls := meter.counts(); calls["events.subscribe"] > 2 || calls["events.subscribe"] == 0 {
		t.Fatalf("expected shared shutdown subscription: %v", calls)
	}
	qaRow(t, s, "first", "Not started")
	qaRow(t, s, "second", "Not started")
}
