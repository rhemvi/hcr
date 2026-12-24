package runner

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-task/task/v3/taskfile/ast"
	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/foundation/core"
)

func TestHTTPReadiness(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	for _, tc := range []struct {
		path   string
		status int
		want   bool
	}{{"/", 200, false}, {"/", 204, true}, {"/redirect", 204, false}} {
		got, err := httpReady(t.Context(), &ast.Ready{HTTP: srv.URL + tc.path, Status: tc.status})
		if err != nil || got != tc.want {
			t.Errorf("%+v: %v %v", tc, got, err)
		}
	}
}

func TestParallelCommandOwnership(t *testing.T) {
	const root, id = "/work/app", "build"
	e := engine{Service: &Service{project: project.Project{Root: root}}, run: "hcr-run-test"}
	seen := map[string]bool{terminalName(root, id): true}
	for _, role := range []string{application, application, deferred} {
		params := core.RunParams{Labels: labels(root, id, role, e.run)}
		e.assignInstance(&params)
		term := core.Terminal{Address: "t5", Name: params.Name, Labels: params.Labels}
		if seen[term.Name] || !owned(term) {
			t.Fatalf("concurrent command not independently manageable: %+v", term)
		}
		seen[term.Name] = true
		term.Labels[runLabel] = "hcr-run-other"
		if owned(term) {
			t.Fatal("parallel terminal accepted under another run")
		}
	}
}

func TestOwnership(t *testing.T) {
	root, id := "/work/app", "db:start"
	app := core.Terminal{Name: terminalName(root, id), Labels: labels(root, id, application, "hcr-run-test"), Address: "t5"}
	if !owned(app) {
		t.Fatal("namespaced task not recognized")
	}
	app.Address = "remote/t5"
	if owned(app) {
		t.Fatal("remote terminal accepted")
	}
	app.Address = "t5"
	app.Labels[commandLabel] = "other"
	if owned(app) {
		t.Fatal("mismatched name accepted")
	}
	app.Labels[commandLabel] = id
	delete(app.Labels, managedLabel)
	if owned(app) {
		t.Fatal("unmanaged terminal accepted")
	}
}
