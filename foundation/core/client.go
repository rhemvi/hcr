package core

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"time"
)

const (
	queryTimeout    = 5 * time.Second
	mutationTimeout = 15 * time.Second
)

type Client struct {
	Socket string
}

type Terminal struct {
	Argv       []string          `json:"argv"`
	Address    string            `json:"address"`
	Name       string            `json:"name"`
	State      string            `json:"state"`
	Reason     string            `json:"reason"`
	CreatedMS  uint64            `json:"created_ms"`
	FinishedMS uint64            `json:"finished_ms"`
	ExitCode   *int              `json:"exit_code"`
	Signal     *int              `json:"signal"`
	Labels     map[string]string `json:"labels"`
}

type RunParams struct {
	Argv   []string          `json:"argv"`
	CWD    string            `json:"cwd"`
	Env    map[string]string `json:"env"`
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels"`
}

type RPCError struct {
	Code    int
	Message string
	Kind    string
	Hint    string
}

func (e *RPCError) Error() string {
	message := fmt.Sprintf("Core RPC error %d: %s", e.Code, e.Message)
	if e.Kind != "" {
		message += " (" + e.Kind + ")"
	}
	if e.Hint != "" {
		message += "; " + e.Hint
	}
	return message
}

type Machine struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}

type Inventory struct {
	Terminals []Terminal `json:"terminals"`
	Machines  []Machine  `json:"machines"`
}

func (c Client) Machines(ctx context.Context) ([]Machine, error) {
	result, err := call[Inventory](ctx, c, "machine.list", struct{}{}, queryTimeout)
	return result.Machines, err
}

func (c Client) List(ctx context.Context, labels map[string]string) ([]Terminal, error) {
	list, err := c.Inventory(ctx, labels)
	return list.Terminals, err
}

func (c Client) Inventory(ctx context.Context, labels map[string]string) (Inventory, error) {
	params := struct {
		All    bool              `json:"all"`
		Labels map[string]string `json:"labels"`
	}{All: true, Labels: labels}
	list, err := call[Inventory](ctx, c, "terminal.list", params, queryTimeout)
	if err == nil && list.Terminals == nil {
		return Inventory{}, fmt.Errorf("terminal.list: missing terminals in result")
	}
	return list, err
}

func (c Client) Run(ctx context.Context, params RunParams) (Terminal, error) {
	launch := struct {
		RunParams
		Wait     bool `json:"wait"`
		NoParent bool `json:"no_parent"`
	}{RunParams: params, Wait: false, NoParent: true}
	return c.terminal(ctx, "terminal.run", launch, mutationTimeout)
}

type terminalParams struct {
	Terminal string `json:"terminal"`
}

func (c Client) Get(ctx context.Context, address string) (Terminal, error) {
	return c.terminal(ctx, "terminal.get", terminalParams{address}, queryTimeout)
}

func (c Client) terminal(ctx context.Context, method string, params any, timeout time.Duration) (Terminal, error) {
	terminal, err := call[Terminal](ctx, c, method, params, timeout)
	if err == nil && terminal.Address == "" {
		return Terminal{}, fmt.Errorf("%s: missing address in result", method)
	}
	return terminal, err
}

func (c Client) Kill(ctx context.Context, address string) error {
	_, err := call[struct{}](ctx, c, "terminal.kill", terminalParams{address}, mutationTimeout)
	return err
}

func (c Client) Remove(ctx context.Context, address string) error {
	_, err := call[struct{}](ctx, c, "terminal.rm", terminalParams{address}, mutationTimeout)
	return err
}

func (c Client) Label(ctx context.Context, address string, labels map[string]string) error {
	params := struct {
		Terminal string            `json:"terminal"`
		Labels   map[string]string `json:"labels"`
	}{address, labels}
	_, err := call[struct{}](ctx, c, "terminal.label", params, mutationTimeout)
	return err
}

func (c Client) Read(ctx context.Context, address string) (string, error) {
	return c.read(ctx, address, 100)
}

// ReadHistory requests all retained scrollback in addition to the current screen.
func (c Client) ReadHistory(ctx context.Context, address string) (string, error) {
	return c.read(ctx, address, 1<<31-1)
}

func (c Client) read(ctx context.Context, address string, lines int) (string, error) {
	params := struct {
		Terminal string `json:"terminal"`
		Lines    int    `json:"lines"`
	}{Terminal: address, Lines: lines}
	type result struct {
		Text *string `json:"text"`
	}
	output, err := call[result](ctx, c, "terminal.read", params, queryTimeout)
	if err != nil {
		return "", err
	}
	if output.Text == nil {
		return "", fmt.Errorf("terminal.read: missing text in result")
	}
	return *output.Text, nil
}

func (c Client) DocGet(ctx context.Context, name string, value any) (uint64, error) {
	return c.DocGetOn(ctx, "", name, value)
}

func (c Client) DocGetOn(ctx context.Context, on, name string, value any) (uint64, error) {
	params := struct {
		On   string `json:"on,omitempty"`
		Name string `json:"name"`
	}{on, name}
	type result struct {
		Version *uint64         `json:"version"`
		Value   json.RawMessage `json:"value"`
	}
	doc, err := call[result](ctx, c, "doc.get", params, queryTimeout)
	if err != nil {
		return 0, err
	}
	if doc.Version == nil {
		return 0, fmt.Errorf("doc.get: missing version in result")
	}
	if err := json.Unmarshal(doc.Value, value); err != nil {
		return 0, fmt.Errorf("doc.get value: %w", err)
	}
	return *doc.Version, nil
}

func (c Client) DocSet(ctx context.Context, name string, version uint64, value any) (uint64, error) {
	return c.DocSetOn(ctx, "", name, version, value)
}

func (c Client) DocSetOn(ctx context.Context, on, name string, version uint64, value any) (uint64, error) {
	params := struct {
		On      string `json:"on,omitempty"`
		Name    string `json:"name"`
		Version uint64 `json:"version"`
		Value   any    `json:"value"`
	}{on, name, version, value}
	type result struct {
		Version *uint64 `json:"version"`
	}
	doc, err := call[result](ctx, c, "doc.set", params, mutationTimeout)
	if err != nil {
		return 0, err
	}
	if doc.Version == nil {
		return 0, fmt.Errorf("doc.set: missing version in result")
	}
	return *doc.Version, nil
}

type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

func call[T any](ctx context.Context, c Client, method string, params any, timeout time.Duration) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("%s: %w", method, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	result, err := plain[T](conn, bufio.NewReader(conn), method, params)
	if err != nil && ctx.Err() != nil {
		return result, fmt.Errorf("%s: %w", method, ctx.Err())
	}
	return result, err
}

func plain[T any](conn net.Conn, reader *bufio.Reader, method string, params any) (T, error) {
	var zero T
	req := request{JSONRPC: "2.0", ID: 1, Method: method, Params: params}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return zero, fmt.Errorf("%s request: %w", method, err)
	}
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return zero, fmt.Errorf("%s response: %w", method, err)
	}
	return decode[T](req, line)
}

func decode[T any](req request, line []byte) (T, error) {
	var zero T
	var response struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Result  *T     `json:"result"`
		Error   *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Data    struct {
				Kind string `json:"kind"`
				Hint string `json:"hint"`
			} `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(line, &response); err != nil {
		return zero, fmt.Errorf("%s response: %w", req.Method, err)
	}
	if response.JSONRPC != req.JSONRPC || response.ID != req.ID {
		return zero, fmt.Errorf("%s: unexpected JSON-RPC version %q or id %d", req.Method, response.JSONRPC, response.ID)
	}
	if (response.Result == nil) == (response.Error == nil) {
		return zero, fmt.Errorf("%s: expected exactly one result or error", req.Method)
	}
	if failure := response.Error; failure != nil {
		return zero, &RPCError{
			Code:    failure.Code,
			Message: failure.Message,
			Kind:    failure.Data.Kind,
			Hint:    failure.Data.Hint,
		}
	}
	return *response.Result, nil
}
