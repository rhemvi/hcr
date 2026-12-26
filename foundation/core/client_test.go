package core

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func listen(t *testing.T) (Client, net.Listener) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "core.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	return Client{Socket: socket}, listener
}

func expectRPC(t *testing.T, method, params, response string) Client {
	t.Helper()
	client, listener := listen(t)
	done := make(chan struct{})
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
		<-done
	})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Error(err)
			return
		}
		reader := bufio.NewReader(conn)
		line, err := reader.ReadBytes('\n')
		if err != nil {
			t.Errorf("reading NDJSON request: %v", err)
			return
		}
		expected := `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
		var got, want any
		if err := json.Unmarshal([]byte(expected), &want); err != nil {
			t.Error(err)
		}
		if err := json.Unmarshal(line, &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("request = %s; want %s", line, expected)
		}
		if _, err := io.WriteString(conn, response+"\n"); err != nil {
			t.Error(err)
			return
		}
		if extra, err := reader.ReadByte(); err != io.EOF {
			t.Errorf("expected client to close after one request, got byte %q, err %v", extra, err)
		}
	}()
	return client
}

func TestGet(t *testing.T) {
	client := expectRPC(t, "terminal.get", `{"terminal":"t7"}`, `{"jsonrpc":"2.0","id":1,"result":{"address":"t7","state":"finished","exit_code":1}}`)
	got, err := client.Get(t.Context(), "t7")
	if err != nil || got.Address != "t7" || got.State != "finished" || got.ExitCode == nil || *got.ExitCode != 1 {
		t.Fatalf("Get = %+v, %v", got, err)
	}
}

func TestDocumentRoundTrip(t *testing.T) {
	type task struct {
		Address string `json:"address"`
	}
	want := task{Address: "t7"}
	writer := expectRPC(t, "doc.set", `{"name":"jobs","version":0,"value":{"address":"t7"}}`, `{"jsonrpc":"2.0","id":1,"result":{"version":1}}`)
	version, err := writer.DocSet(t.Context(), "jobs", 0, want)
	if err != nil || version != 1 {
		t.Fatalf("DocSet = %d, %v", version, err)
	}
	reader := expectRPC(t, "doc.get", `{"name":"jobs"}`, `{"jsonrpc":"2.0","id":1,"result":{"version":1,"value":{"address":"t7"}}}`)
	var got task
	readVersion, err := reader.DocGet(t.Context(), "jobs", &got)
	if err != nil || readVersion != version || got != want {
		t.Fatalf("DocGet = %d, %+v, %v", readVersion, got, err)
	}
	stale := expectRPC(t, "doc.set", `{"name":"jobs","version":0,"value":null}`, `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"now at version 1","data":{"kind":"conflict"}}}`)
	_, err = stale.DocSet(t.Context(), "jobs", 0, nil)
	var conflict *RPCError
	if !errors.As(err, &conflict) || conflict.Kind != "conflict" {
		t.Fatalf("stale delete error = %v", err)
	}
}

func TestSubscribeResyncAndCancel(t *testing.T) {
	client := expectRPC(t, "events.subscribe", `{"labels":{"managed":"1"},"docs":["run-*"]}`, `{"jsonrpc":"2.0","id":1,"result":{"seq":1,"terminals":[]}}
{"jsonrpc":"2.0","method":"heartbeat","params":{"seq":1}}
{"jsonrpc":"2.0","method":"event","params":{"seq":2,"type":"created","terminal":"t7"}}
{"jsonrpc":"2.0","method":"missed","params":{"seq":7,"terminals":[]}}
{"jsonrpc":"2.0","method":"event","params":{"seq":8,"type":"doc","data":{"name":"run-1","version":2}}}`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var events []string
	err := client.Subscribe(ctx, map[string]string{"managed": "1"}, []string{"run-*"}, func(kind string) {
		events = append(events, kind)
		if kind == "doc" {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(events, []string{"snapshot", "created", "snapshot", "doc"}) {
		t.Fatalf("events = %v, error = %v", events, err)
	}
}

func TestCanceledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client, listener := listen(t)
	result := make(chan error, 1)
	go func() {
		_, err := client.Get(ctx, "t7")
		result <- err
	}()
	conn := accept(t, listener)
	reader := bufio.NewReader(conn)
	if _, err := reader.ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := reader.ReadByte(); err != io.EOF {
		t.Fatalf("canceled request left connection open: %v", err)
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("Get error = %v", err)
	}
}

func accept(t *testing.T, listener net.Listener) net.Conn {
	t.Helper()
	defer listener.Close()
	deadline := time.Now().Add(2 * time.Second)
	if err := listener.(*net.UnixListener).SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	return conn
}

func TestRun(t *testing.T) {
	client := expectRPC(t, "terminal.run", `{
		"argv":["/usr/bin/probe","hello world","one\ntwo",""],
		"cwd":"/project with spaces",
		"env":{"PATH":"/bin:/usr/bin"},
		"name":"hcr-app",
		"labels":{"hcr.project":"abc","hcr.command":"app"},
		"wait":false,"no_parent":true
	}`, `{"jsonrpc":"2.0","id":1,"result":{"address":"t7","state":"live","created_ms":42,"name":"hcr-app","labels":{"hcr.project":"abc","hcr.command":"app"},"exit_code":null,"signal":null,"reason":null,"pid":123}}`)
	params := RunParams{
		Argv:   []string{"/usr/bin/probe", "hello world", "one\ntwo", ""},
		CWD:    "/project with spaces",
		Env:    map[string]string{"PATH": "/bin:/usr/bin"},
		Name:   "hcr-app",
		Labels: map[string]string{"hcr.project": "abc", "hcr.command": "app"},
	}
	got, err := client.Run(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	want := Terminal{Address: "t7", Name: "hcr-app", State: "live", CreatedMS: 42, Labels: params.Labels}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("terminal = %+v, want %+v", got, want)
	}
}

func TestList(t *testing.T) {
	client := expectRPC(t, "terminal.list", `{"all":true,"labels":{"hcr.project":"abc"}}`, `{"jsonrpc":"2.0","id":1,"result":{"terminals":[{"address":"t2","state":"finished","exit_code":0,"reason":"exited","created_ms":9,"finished_ms":21},{"address":"remote/t3","signal":15}],"hidden_finished":0}}`)
	got, err := client.List(t.Context(), map[string]string{"hcr.project": "abc"})
	if err != nil {
		t.Fatal(err)
	}
	zero, signal := 0, 15
	want := []Terminal{
		{Address: "t2", State: "finished", ExitCode: &zero, Reason: "exited", CreatedMS: 9, FinishedMS: 21},
		{Address: "remote/t3", Signal: &signal},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("terminals = %+v, want %+v", got, want)
	}
}

func TestRead(t *testing.T) {
	text := strings.Repeat("x", 70000)
	client := expectRPC(t, "terminal.read", `{"terminal":"t2","lines":100}`, `{"jsonrpc":"2.0","id":1,"result":{"text":"`+text+`\nlast line"}}`)
	got, err := client.Read(t.Context(), "t2")
	if err != nil {
		t.Fatal(err)
	}
	if got != text+"\nlast line" {
		t.Error("log output did not match")
	}
}

func TestKill(t *testing.T) {
	client := expectRPC(t, "terminal.kill", `{"terminal":"t7"}`, `{"jsonrpc":"2.0","id":1,"result":{"address":"t7","reason":"killed"}}`)
	if err := client.Kill(t.Context(), "t7"); err != nil {
		t.Fatal(err)
	}
}

func TestRPCError(t *testing.T) {
	client := expectRPC(t, "terminal.kill", `{"terminal":"t7"}`, `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"not live","data":{"kind":"finished","hint":"refresh first"}}}`)
	err := client.Kill(t.Context(), "t7")
	var failure *RPCError
	if !errors.As(err, &failure) {
		t.Fatalf("expected RPCError, got %v", err)
	}
	want := RPCError{Code: -32000, Message: "not live", Kind: "finished", Hint: "refresh first"}
	if *failure != want {
		t.Errorf("error = %+v, want %+v", *failure, want)
	}
	for _, part := range []string{"-32000", want.Message, want.Kind, want.Hint} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("%q missing from %q", part, err)
		}
	}
}

func TestBadResponse(t *testing.T) {
	for name, response := range map[string]string{
		"id":      `{"jsonrpc":"2.0","id":2,"result":{"terminals":[]}}`,
		"version": `{"jsonrpc":"1.0","id":1,"result":{"terminals":[]}}`,
		"missing": `{"jsonrpc":"2.0","id":1}`,
		"invalid": `{"jsonrpc":"2.0","id":1,"result":{}}`,
		"both":    `{"jsonrpc":"2.0","id":1,"error":{"code":1},"result":{"terminals":[]}}`,
		"json":    `{"jsonrpc":"2.0","id":1,"result":{"terminals":[]}}{}`,
	} {
		t.Run(name, func(t *testing.T) {
			client := expectRPC(t, "terminal.list", `{"all":true,"labels":{}}`, response)
			if _, err := client.List(t.Context(), map[string]string{}); err == nil {
				t.Errorf("accepted %s", response)
			}
		})
	}
}

func TestSubscribeEventIdentity(t *testing.T) {
	client := expectRPC(t, "events.subscribe", `{"labels":{"managed":"1"},"docs":["run-*"]}`, `{"jsonrpc":"2.0","id":1,"result":{}}
{"jsonrpc":"2.0","method":"event","params":{"type":"finished","terminal":"t7","data":{"exit_code":0}}}
{"jsonrpc":"2.0","method":"missed","params":{"seq":7}}
{"jsonrpc":"2.0","method":"event","params":{"type":"doc","machine":"mini","data":{"name":"run-1","version":2}}}`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var got []Event
	err := client.SubscribeEvents(ctx, map[string]string{"managed": "1"}, []string{"run-*"}, func(e Event) {
		got = append(got, e)
		if e.Type == "doc" {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || len(got) != 4 || got[0].Type != "snapshot" || got[1].Terminal != "t7" || got[1].Type != "finished" || got[2].Type != "snapshot" || got[3].Machine != "mini" || got[3].Data.Name != "run-1" || got[3].Data.Version != 2 {
		t.Fatalf("events=%+v err=%v", got, err)
	}
}

func TestMachineRouting(t *testing.T) {
	inventory := expectRPC(t, "terminal.list", `{"all":true,"labels":{"hcr.managed":"1"}}`, `{"jsonrpc":"2.0","id":1,"result":{"terminals":[{"address":"mini/t3"}],"machines":[{"name":"mini","id":"abc","state":"connected"}]}}`)
	got, err := inventory.Inventory(t.Context(), map[string]string{"hcr.managed": "1"})
	if err != nil || len(got.Machines) != 1 || got.Machines[0] != (Machine{ID: "abc", Name: "mini", State: "connected"}) || len(got.Terminals) != 1 || got.Terminals[0].Address != "mini/t3" {
		t.Fatalf("inventory %+v: %v", got, err)
	}
	get := expectRPC(t, "doc.get", `{"name":"run","on":"abc"}`, `{"jsonrpc":"2.0","id":1,"result":{"version":4,"value":{"address":"t3"}}}`)
	var doc map[string]string
	version, err := get.DocGetOn(t.Context(), "abc", "run", &doc)
	if err != nil || version != 4 || doc["address"] != "t3" {
		t.Fatalf("doc %+v: %v", doc, err)
	}
	set := expectRPC(t, "doc.set", `{"name":"run","on":"abc","version":4,"value":{"address":"t3"}}`, `{"jsonrpc":"2.0","id":1,"result":{"version":5}}`)
	if version, err := set.DocSetOn(t.Context(), "abc", "run", version, doc); err != nil || version != 5 {
		t.Fatalf("set version %d: %v", version, err)
	}
}
