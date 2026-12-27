package runner

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"testing"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/foundation/core"
)

// Replay Core's combined response over a socket, including repeated task names across hosts.
func BenchmarkTaskList(b *testing.B) {
	for _, tc := range []struct{ machines, tasks int }{{1, 10}, {1, 100}, {5, 20}, {10, 100}} {
		b.Run(fmt.Sprintf("%dx%d", tc.machines, tc.tasks), func(b *testing.B) {
			const root = "/work/demo"
			var terminals []core.Terminal
			var machines []map[string]string
			for m := range tc.machines {
				prefix := ""
				if m != 0 {
					name := fmt.Sprintf("box%d", m)
					machines = append(machines, map[string]string{"name": name, "id": "id-" + name, "state": "connected"})
					prefix = name + "/"
				}
				for i := range tc.tasks {
					id := fmt.Sprintf("task-%04d", i)
					terminals = append(terminals, core.Terminal{Address: fmt.Sprintf("%st%d", prefix, i+1), Name: terminalName(root, id), State: "live", Labels: labels(root, id, application, "hcr-run-test")})
				}
			}
			response, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"terminals": terminals, "machines": machines}})
			if err != nil {
				b.Fatal(err)
			}
			response = append(response, '\n')
			socket := filepath.Join(b.TempDir(), "list.sock")
			listener, err := net.Listen("unix", socket)
			if err != nil {
				b.Fatal(err)
			}
			defer listener.Close()
			go func() {
				for {
					c, err := listener.Accept()
					if err != nil {
						return
					}
					request, _ := bufio.NewReader(c).ReadBytes('\n')
					var rpc struct{ Method string }
					if json.Unmarshal(request, &rpc) == nil && rpc.Method == "doc.get" {
						_, _ = c.Write([]byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"value\":null,\"version\":0}}\n"))
					} else {
						_, _ = c.Write(response)
					}
					c.Close()
				}
			}()
			service := New(project.Project{Root: root}, core.Client{Socket: socket}, "")
			b.ReportAllocs()
			for b.Loop() {
				rows, err := service.List(b.Context())
				if err != nil || len(rows) != len(terminals) {
					b.Fatalf("got %d rows: %v", len(rows), err)
				}
			}
		})
	}
}
