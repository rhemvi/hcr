package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
)

type taskRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type taskReply struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  *taskSnapshot   `json:"result,omitempty"`
	Error   *taskError      `json:"error,omitempty"`
}

type taskError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type taskSnapshot struct {
	Directory string     `json:"directory"`
	Tasks     []taskInfo `json:"tasks"`
}

type taskInfo struct {
	Project     string `json:"project"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status"`
	Detail      string `json:"detail,omitempty"`
	Address     string `json:"address,omitempty"`
	Active      bool   `json:"active"`
}

type taskView struct {
	directory string
	service   *runner.Service
}

func (v taskView) snapshot(ctx context.Context) (*taskSnapshot, error) {
	rows, err := v.service.LocalTasks(ctx)
	if err != nil {
		return nil, err
	}
	result := &taskSnapshot{Directory: v.directory, Tasks: make([]taskInfo, len(rows))}
	for i, row := range rows {
		result.Tasks[i] = taskInfo{
			Project: row.Root, Name: row.ID, Description: row.Description,
			Status: row.Status, Detail: row.Detail, Address: row.ControlAddress(),
			Active: row.Live || row.Pending,
		}
	}
	return result, nil
}

func parseTaskRequest(line []byte) (taskRequest, string, *taskError) {
	var req taskRequest
	if !json.Valid(line) {
		return taskRequest{ID: json.RawMessage("null")}, "", &taskError{-32700, "Parse error"}
	}
	if json.Unmarshal(line, &req) != nil || req.Version != "2.0" || req.Method == "" ||
		(len(req.ID) > 0 && !bytes.ContainsAny(req.ID[:1], `"0123456789-n`)) {
		return taskRequest{ID: json.RawMessage("null")}, "", &taskError{-32600, "Invalid request"}
	}
	if req.Method != "task.list" && req.Method != "task.subscribe" {
		return req, "", &taskError{-32601, "Method not found"}
	}
	if len(req.Params) == 0 {
		return req, "", nil
	}
	var params map[string]any
	if json.Unmarshal(req.Params, &params) == nil && params != nil {
		if len(params) == 0 {
			return req, "", nil
		}
		if dir, ok := params["directory"].(string); ok && len(params) == 1 {
			return req, dir, nil
		}
	}
	return req, "", &taskError{-32602, "Expected an object with an optional directory string"}
}

type taskSession struct {
	client  core.Client
	updates chan struct{}
	stopped chan error
	view    *taskView
	last    *taskSnapshot
}

// Establish Core's subscription before reading the initial snapshot.
func (s *taskSession) watch(ctx context.Context, service *runner.Service) error {
	s.updates = make(chan struct{}, 1)
	s.stopped = make(chan error, 1)
	go func() {
		s.stopped <- service.Watch(ctx, func() {
			select {
			case s.updates <- struct{}{}:
			default:
			}
		})
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-s.stopped:
		return err
	case <-s.updates:
		return nil
	}
}

func (s *taskSession) request(ctx context.Context, line []byte, out *json.Encoder) error {
	req, dir, problem := parseTaskRequest(line)
	if req.ID == nil {
		return nil
	}
	reply := taskReply{Version: "2.0", ID: req.ID, Error: problem}
	if problem != nil {
		return out.Encode(reply)
	}
	var p project.Project
	if dir != "" {
		var err error
		p, err = project.FromHome(ctx, dir)
		if err != nil {
			reply.Error = &taskError{-32602, err.Error()}
			return out.Encode(reply)
		}
	}
	view := taskView{dir, runner.New(p, s.client, "")}
	subscribe := req.Method == "task.subscribe"
	if subscribe && s.updates == nil {
		if err := s.watch(ctx, view.service); err != nil {
			return fmt.Errorf("watch tasks: %w", err)
		}
	}
	result, err := view.snapshot(ctx)
	if err != nil {
		reply.Error = &taskError{-32000, err.Error()}
	} else {
		reply.Result = result
		if subscribe {
			s.view, s.last = &view, result
		}
	}
	return out.Encode(reply)
}

func (s *taskSession) refresh(ctx context.Context, out *json.Encoder) error {
	if s.view == nil {
		return nil
	}
	result, err := s.view.snapshot(ctx)
	if err != nil {
		return err
	}
	if slices.Equal(result.Tasks, s.last.Tasks) {
		return nil
	}
	s.last = result
	return out.Encode(map[string]any{"jsonrpc": "2.0", "method": "task.updated", "params": result})
}

func readTaskRequests(ctx context.Context, input io.Reader, requests chan<- []byte, done chan<- error) {
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		select {
		case requests <- bytes.Clone(scanner.Bytes()):
		case <-ctx.Done():
			return
		}
	}
	done <- scanner.Err()
}

// A single writer orders subscription replacements, responses and notifications.
func serveTasks(ctx context.Context, client core.Client, input io.Reader, output io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	requests := make(chan []byte)
	done := make(chan error, 1)
	go readTaskRequests(ctx, input, requests, done)
	out := json.NewEncoder(output)
	s := taskSession{client: client}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			return err
		case line := <-requests:
			if err := s.request(ctx, line, out); err != nil {
				return err
			}
		case <-s.updates:
			if err := s.refresh(ctx, out); err != nil {
				return err
			}
		case err := <-s.stopped:
			return fmt.Errorf("watch tasks: %w", err)
		}
	}
}
