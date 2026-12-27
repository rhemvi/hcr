package runner

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/foundation/core"
)

func TestRemoteStopValidation(t *testing.T) {
	const root, id, run = "/srv/web", "serve", "hcr-run-x"
	task := core.Terminal{Name: terminalName(root, id), Address: "box/t1", Labels: labels(root, id, application, run)}
	coord := core.Terminal{Name: run, Address: "box/t2", Labels: labels(root, run, coordinator, run)}
	live := Row{Root: root, ID: id, Machine: "box", MachineID: "stable", Address: task.Address, Live: true, run: run}
	pending := Row{Root: root, ID: id, Machine: "box", MachineID: "stable", Pending: true, coordinator: coord.Address, run: run}
	if !live.matchesRemote(task) || !pending.matchesRemote(coord) || live.route(task.Address) != "stable/t1" {
		t.Fatal("valid task rejected")
	}
	for _, address := range []string{"t1", "other/t1", "box/t2", "box/other/t1"} {
		changed := task
		changed.Address = address
		if live.matchesRemote(changed) {
			t.Fatalf("accepted %q", address)
		}
	}
	task.Labels[runLabel] = "hcr-run-other"
	if live.matchesRemote(task) {
		t.Fatal("accepted a different execution")
	}
	coord.Labels[roleLabel] = application
	if pending.matchesRemote(coord) {
		t.Fatal("cancelled through an application terminal")
	}
}

// One unreadable coordinator must not hide another run, route a foreign step or disconnect local tasks.
func TestPartialRemoteInventory(t *testing.T) {
	const root = "/srv/app"
	var terms []core.Terminal
	for _, run := range []string{"hcr-run-bad", "hcr-run-good"} {
		terms = append(terms, core.Terminal{Address: "mini/" + run, Name: run, Labels: labels(root, run, coordinator, run), State: "live"})
	}
	for _, address := range []string{"t1", "mini/t1", "unknown/t1", "offline/t1", "mini/other/t1"} {
		terms = append(terms, core.Terminal{Address: address, Name: terminalName(root, "api"), State: "live", Labels: labels(root, "api", application, "hcr-run-bad")})
	}
	list := core.Inventory{Terminals: terms, Machines: []core.Machine{{Name: "mini", ID: "abc", State: "connected"}, {Name: "offline", ID: "def", State: "unreachable"}}}
	socket := filepath.Join(t.TempDir(), "core.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	defer func() { listener.Close(); workers.Wait() }()
	workers.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			workers.Go(func() {
				defer conn.Close()
				if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
					t.Error(err)
					return
				}
				var req struct {
					Method string
					Params struct{ On, Name string }
				}
				if err := json.NewDecoder(conn).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				response := map[string]any{"jsonrpc": "2.0", "id": 1}
				switch {
				case req.Method == "terminal.list":
					response["result"] = list
				case req.Method == "doc.get" && req.Params.On == "" && req.Params.Name == registryDocument:
					response["result"] = map[string]any{"value": nil, "version": 0}
				case req.Method == "doc.get" && req.Params.On == "abc" && req.Params.Name == "hcr-run-good":
					doc := snapshot{Tasks: map[string]progress{"waiting": {State: "Waiting", Steps: []commandStep{{Address: "other/t1"}}}}}
					response["result"] = map[string]any{"value": doc, "version": 1}
				case req.Method == "doc.get" && req.Params.On == "abc" && req.Params.Name == "hcr-run-bad":
					response["error"] = map[string]any{"code": -1, "message": "unavailable"}
				default:
					t.Errorf("unexpected RPC: %+v", req)
					return
				}
				if err := json.NewEncoder(conn).Encode(response); err != nil {
					t.Error(err)
				}
			})
		}
	})
	service := New(project.Project{Root: root}, core.Client{Socket: socket}, "")
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	rows, machines, err := service.Overview(ctx)
	if err != nil || len(rows) != 3 || rows[0].Address != "t1" || rows[1].Address != "mini/t1" || !rows[2].Pending ||
		len(machines) != 2 || machines[0].Name != "mini" || !machines[0].Partial || machines[0].Pending != 1 ||
		machines[1].Name != "offline" || machines[1].State != "unreachable" {
		t.Fatalf("partial results: %+v, %+v, %v", rows, machines, err)
	}
	if got := service.Read(ctx, rows[2], nil); len(got) != 1 || got[0].Address != "" || got[0].Problem == "" {
		t.Fatalf("foreign step accepted: %+v", got)
	}
}
