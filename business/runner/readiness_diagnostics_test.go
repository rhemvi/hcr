package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-task/task/v3"
	"github.com/go-task/task/v3/taskfile/ast"
)

func TestReadinessLastCompletedResponse(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(http.StatusNotFound)
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			cancel()
			<-r.Context().Done()
		}
	}))
	defer srv.Close()
	p := readinessProbe{cmd: task.Command{Ready: &ast.Ready{HTTP: srv.URL, Status: 204, Timeout: time.Second}}}
	for range 3 {
		if ready, err := p.check(ctx, ""); ready || err != nil {
			t.Fatalf("expected retry, got ready=%v, err=%v", ready, err)
		}
	}
	detail := p.timeoutDetail()
	if !strings.Contains(detail, "503") || !strings.Contains(detail, "204") || strings.Contains(detail, "404") {
		t.Fatalf("last HTTP response lost: %s", detail)
	}
}

func TestReadinessConnectionDiagnostic(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	address := srv.Listener.Addr().String()
	srv.Close()
	for _, r := range []*ast.Ready{
		{HTTP: "http://user:password@" + address + "/?token=secret", Status: 200},
		{TCP: address},
	} {
		p := readinessProbe{cmd: task.Command{Ready: r}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		ready, err := p.check(ctx, "")
		cancel()
		if ready || err != nil {
			t.Fatalf("expected retry on connection failure, got ready=%v, err=%v", ready, err)
		}
		detail := p.timeoutDetail()
		if !strings.Contains(detail, address) || !strings.Contains(detail, "refused") || strings.Contains(detail, "secret") || strings.Contains(detail, "password") {
			t.Fatalf("missing or unsafe connection error: %s", detail)
		}
	}
}
