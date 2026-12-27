package runner

import (
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/foundation/core"
)

func TestRegisteredDiscoveryRefresh(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "core.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var response atomic.Pointer[Discovery]
	var requests atomic.Int32
	var worker sync.WaitGroup
	defer func() { listener.Close(); worker.Wait() }()
	worker.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			requests.Add(1)
			var req struct {
				Method string
				Params struct{ On, CWD string }
			}
			if err := json.NewDecoder(conn).Decode(&req); err != nil || req.Method != "machine.exec" || req.Params.On != "stable-id" || req.Params.CWD != "/srv/app" {
				t.Errorf("unexpected request: %+v %v", req, err)
			}
			stdout, err := json.Marshal(response.Load())
			if err != nil {
				t.Error(err)
			}
			result := core.ExecResult{Code: new(int), Stdout: stdout}
			if err := json.NewEncoder(conn).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result}); err != nil {
				t.Error(err)
			}
			conn.Close()
		}
	})
	s := New(project.Project{}, core.Client{Socket: socket}, "")
	p := RegisteredProject{MachineID: "stable-id", Machine: "mini", Root: "/srv/app"}
	response.Store(&Discovery{Root: p.Root, Tasks: []project.Definition{{Name: "before"}}})
	first, err := s.discoverRegistered(t.Context(), p)
	if err != nil || len(first) != 1 {
		t.Fatalf("initial discovery: %+v, %v", first, err)
	}
	first[0].qualify(core.Machine{Name: "mini", ID: p.MachineID})
	response.Store(&Discovery{Root: p.Root, Tasks: []project.Definition{{Name: "after"}}})
	cached, err := s.discoverRegistered(t.Context(), p)
	if err != nil || len(cached) != 1 || cached[0].ID != "before" || cached[0].Machine != "" || requests.Load() != 1 {
		t.Fatalf("cache leaked qualified rows or rediscovered: %+v, %v", cached, err)
	}
	expire := func() {
		entry := s.discovery.entries[p]
		entry.expires = time.Now().Add(-time.Second)
		s.discovery.entries[p] = entry
	}
	expire()
	fresh, err := s.discoverRegistered(t.Context(), p)
	if err != nil || len(fresh) != 1 || fresh[0].ID != "after" || !fresh[0].Registered || fresh[0].Local {
		t.Fatalf("stale discovery: %+v, %v", fresh, err)
	}
	for _, root := range []string{"relative", "/srv/other", "/srv/sub/../app", "/srv/\x1b[2J"} {
		expire()
		response.Store(&Discovery{Root: root, Tasks: []project.Definition{{Name: "wrong"}}})
		if rows, err := s.discoverRegistered(t.Context(), p); err == nil || len(rows) != 0 {
			t.Fatalf("accepted changed root %q: %+v, %v", root, rows, err)
		}
	}
}
