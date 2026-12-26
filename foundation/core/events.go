package core

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"time"
)

type Event struct {
	Machine  string `json:"machine"`
	Type     string `json:"type"`
	Terminal string `json:"terminal"`
	Data     struct {
		Name    string `json:"name"`
		Version uint64 `json:"version"`
	} `json:"data"`
}

// Subscribe reports a snapshot on connection or missed events, then each event type in order.
func (c Client) Subscribe(ctx context.Context, labels map[string]string, docs []string, notify func(string)) error {
	return c.SubscribeEvents(ctx, labels, docs, func(event Event) { notify(event.Type) })
}

// SubscribeEvents includes terminal and document identifiers for targeted refreshes.
func (c Client) SubscribeEvents(ctx context.Context, labels map[string]string, docs []string, notify func(Event)) error {
	dialer := net.Dialer{Timeout: queryTimeout}
	conn, err := dialer.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return fmt.Errorf("events.subscribe: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := conn.SetDeadline(time.Now().Add(queryTimeout)); err != nil {
		return err
	}
	params := struct {
		Labels map[string]string `json:"labels,omitempty"`
		Docs   []string          `json:"docs,omitempty"`
	}{labels, docs}
	reader := bufio.NewReader(conn)
	if _, err := plain[struct{}](conn, reader, "events.subscribe", params); err != nil {
		return err
	}
	notify(Event{Type: "snapshot"})
	decoder := json.NewDecoder(reader)
	for ctx.Err() == nil {
		if err := conn.SetReadDeadline(time.Now().Add(45 * time.Second)); err != nil {
			return err
		}
		var msg struct {
			Method string `json:"method"`
			Params Event  `json:"params"`
		}
		if err := decoder.Decode(&msg); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("events.subscribe: %w", err)
		}
		switch msg.Method {
		case "missed":
			notify(Event{Type: "snapshot"})
		case "event":
			notify(msg.Params)
		}
	}
	return ctx.Err()
}
