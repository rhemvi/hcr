package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rhemvi/hcr/foundation/core"
)

func TestTaskProtocolErrors(t *testing.T) {
	input := strings.NewReader(`{
{"jsonrpc":"2.0","method":"task.run","id":9}
{"jsonrpc":"2.0","method":"task.list","params":{"directory":"../secret"},"id":"bad"}
{"jsonrpc":"2.0","method":"task.subscribe","params":{"path":"x"},"id":2}
{"jsonrpc":"2.0","method":"task.list"}
{"jsonrpc":"2.0","method":"task.list","id":true}
`)
	var output bytes.Buffer
	if err := serveTasks(t.Context(), core.Client{}, input, &output); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 5 {
		t.Fatal(output.String())
	}
	for i, want := range []struct {
		id   string
		code int
	}{{"null", -32700}, {"9", -32601}, {`"bad"`, -32602}, {"2", -32602}, {"null", -32600}} {
		var reply taskReply
		if err := json.Unmarshal([]byte(lines[i]), &reply); err != nil || string(reply.ID) != want.id || reply.Error == nil || reply.Error.Code != want.code || reply.Version != "2.0" {
			t.Fatalf("unexpected reply %s: %v", lines[i], err)
		}
	}
}

func TestQAConnect(t *testing.T) {
	if os.Getenv("HCR_LIVE_QA") != "1" {
		t.Skip("run task go:qa for isolated Herdr Core tests")
	}
	binary := qaBinary(t)
	q := startQACore(t, binary)
	home := filepath.Dir(q.client.Socket)
	dir := filepath.Join(home, "projects", "frontend")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	qaFile(t, dir, "Taskfile.yml", `version: '3'
tasks:
  serve:
    desc: Preview server
    cmds: ['while [ ! -f done ]; do sleep 0.1; done']
  hidden:
    internal: true
    cmds: ['true']
`)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "connect")
	cmd.Env = q.env
	cmd.Dir = t.TempDir()
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("connect: %v: %s", err, stderr.String())
		}
	}()
	decoder := json.NewDecoder(out)
	read := func(id int, wantDir string) taskSnapshot {
		t.Helper()
		for {
			var msg struct {
				ID     int
				Method string
				Result *taskSnapshot
				Params *taskSnapshot
				Error  *taskError
			}
			if err := decoder.Decode(&msg); err != nil {
				t.Fatal(err)
			}
			if wantDir == "missing" && msg.ID == id && msg.Error != nil && msg.Error.Code == -32602 {
				return taskSnapshot{}
			}
			if msg.Error != nil || wantDir == "missing" && msg.ID == id {
				t.Fatalf("unexpected response: %+v", msg)
			}
			if msg.Method == "task.updated" && id != 0 {
				continue
			}
			if msg.ID != id {
				t.Fatalf("unexpected id %d", msg.ID)
			}
			result := msg.Result
			if id == 0 && msg.Method == "task.updated" {
				result = msg.Params
			}
			if result == nil || result.Directory != wantDir || result.Tasks == nil {
				t.Fatalf("unexpected snapshot %+v", result)
			}
			return *result
		}
	}
	request := func(id int, method, directory string) taskSnapshot {
		t.Helper()
		if _, err := fmt.Fprintf(in, `{"jsonrpc":"2.0","id":%d,"method":%q,"params":{"directory":%q}}`+"\n", id, method, directory); err != nil {
			t.Fatal(err)
		}
		return read(id, directory)
	}
	const path = "projects/frontend"
	if initial := request(1, "task.subscribe", ""); len(initial.Tasks) != 0 {
		t.Fatal(initial)
	}
	if project := request(2, "task.list", path); len(project.Tasks) != 1 || project.Tasks[0].Name != "serve" || project.Tasks[0].Status != "Not started" {
		t.Fatal(project)
	}
	launch := exec.CommandContext(ctx, binary, "serve", "--detach")
	launch.Dir = dir
	launch.Env = q.env
	if result, err := launch.CombinedOutput(); err != nil {
		t.Fatalf("launch: %s: %v", result, err)
	}
	for {
		update := read(0, "")
		if len(update.Tasks) == 1 && update.Tasks[0].Status == "Running" && update.Tasks[0].Active {
			break
		}
	}
	if scoped := request(3, "task.subscribe", path); len(scoped.Tasks) != 1 || scoped.Tasks[0].Description != "Preview server" || scoped.Tasks[0].Address == "" {
		t.Fatal(scoped)
	}
	request(5, "task.subscribe", "missing")
	qaFile(t, dir, "done", "")
	for {
		update := read(0, path)
		if len(update.Tasks) == 1 && update.Tasks[0].Status == "Completed" && !update.Tasks[0].Active {
			break
		}
	}
	if machine := request(4, "task.subscribe", ""); len(machine.Tasks) != 0 {
		t.Fatal(machine)
	}
}
