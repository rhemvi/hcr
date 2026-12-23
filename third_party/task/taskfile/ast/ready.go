package ast

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/go-task/task/v3/errors"
)

type Ready struct {
	TCP, HTTP, Cmd, Log string
	Started             bool
	Status              int
	Interval, Timeout   time.Duration
}

func (r *Ready) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return errors.NewTaskfileDecodeError(nil, node).WithMessage("ready must be an object")
	}
	var hasStatus, hasStarted bool
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		want := "!!str"
		switch key.Value {
		case "tcp", "http", "cmd", "log":
			if strings.TrimSpace(value.Value) == "" {
				return errors.NewTaskfileDecodeError(nil, value).WithMessage("ready.%s must not be empty", key.Value)
			}
		case "started":
			want = "!!bool"
			hasStarted = true
		case "status":
			want = "!!int"
			hasStatus = true
		case "interval", "timeout":
		default:
			return errors.NewTaskfileDecodeError(nil, key).WithMessage("unknown ready field %q", key.Value)
		}
		if value.ShortTag() != want {
			return errors.NewTaskfileDecodeError(nil, value).WithMessage("ready.%s must be %s", key.Value, want[2:])
		}
	}
	type plain Ready
	*r = Ready{Interval: time.Second, Timeout: 30 * time.Second, Status: 200}
	if err := node.Decode((*plain)(r)); err != nil {
		return errors.NewTaskfileDecodeError(err, node).WithMessage("invalid ready field: %v", err)
	}
	if hasStarted && !r.Started {
		return errors.NewTaskfileDecodeError(nil, node).WithMessage("ready.started must be true")
	}
	if hasStatus && r.HTTP == "" {
		return errors.NewTaskfileDecodeError(nil, node).WithMessage("ready.status requires ready.http")
	}
	if err := r.validate(true); err != nil {
		return errors.NewTaskfileDecodeError(err, node).WithMessage("%s", err)
	}
	return nil
}

func (r *Ready) Validate() error {
	return r.validate(false)
}

func (r *Ready) validate(templates bool) error {
	strategies := 0
	for _, value := range [...]string{r.TCP, r.HTTP, r.Cmd, r.Log} {
		if strings.TrimSpace(value) != "" {
			strategies++
		}
	}
	if r.Started {
		strategies++
	}
	if strategies != 1 {
		return fmt.Errorf("ready requires exactly one of tcp, http, cmd, log, or started: true")
	}
	if r.Timeout <= 0 || r.Interval <= 0 {
		return fmt.Errorf("ready.timeout and ready.interval must be positive durations")
	}
	if r.Status < 100 || r.Status > 599 {
		return fmt.Errorf("ready.status must be an HTTP status code from 100 to 599")
	}
	if r.TCP != "" && !(templates && strings.Contains(r.TCP, "{{")) {
		host, port, err := net.SplitHostPort(r.TCP)
		if err != nil || strings.ContainsAny(host, " \t\r\n/") || !validPort(port) {
			return fmt.Errorf("ready.tcp must be a host:port address")
		}
	}
	if r.HTTP != "" && !(templates && strings.Contains(r.HTTP, "{{")) {
		u, err := url.Parse(r.HTTP)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || (u.Port() != "" && !validPort(u.Port())) {
			return fmt.Errorf("ready.http must be an HTTP or HTTPS URL")
		}
	}
	return nil
}

func validPort(s string) bool {
	port, err := strconv.ParseUint(s, 10, 16)
	return err == nil && port > 0
}
