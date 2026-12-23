package ast

import (
	"testing"
	"time"

	"go.yaml.in/yaml/v4"
)

func TestReadyDecode(t *testing.T) {
	var task Task
	if err := yaml.Unmarshal([]byte("cmd: serve\nready: {http: 'https://localhost/health'}"), &task); err != nil {
		t.Fatal(err)
	}
	want := Ready{HTTP: "https://localhost/health", Interval: time.Second, Timeout: 30 * time.Second, Status: 200}
	if task.Ready == nil || *task.Ready != want {
		t.Fatalf("got ready %+v, want %+v", task.Ready, want)
	}
	copy := task.DeepCopy()
	copy.Ready.HTTP = "http://localhost:9000"
	if task.Ready.HTTP != want.HTTP {
		t.Fatal("changing the copy changed the original probe")
	}
}

func TestInvalidReady(t *testing.T) {
	for _, ready := range []string{
		"null", "true", "[]", "{}", "{started: false}", "{started: 'true'}", "{log: ' '}", "{cmd: 1}",
		"{cmd: probe, started: true}", "{cmd: probe, log: listening}", "{log: listening, typo: bad}",
		"{started: true, interval: 0s}", "{cmd: probe, timeout: -1s}", "{cmd: probe, timeout: tomorrow}",
		"{tcp: 'localhost'}", "{tcp: 'localhost:65536'}", "{http: 'ftp://localhost'}", "{http: 'http://'}",
		"{tcp: 'localhost:5432', status: 200}", "{http: 'http://localhost', status: 600}",
	} {
		t.Run(ready, func(t *testing.T) {
			var task Task
			if err := yaml.Unmarshal([]byte("cmd: serve\nready: "+ready), &task); err == nil {
				t.Fatalf("accepted ready: %s", ready)
			}
		})
	}
	for _, commands := range []string{"deps: [db]", "cmds: [{defer: cleanup}]", "cmds: [prepare, {task: serve}]"} {
		var task Task
		if err := yaml.Unmarshal([]byte(commands+"\nready: {started: true}"), &task); err == nil {
			t.Fatalf("accepted ready without a final shell command: %s", commands)
		}
	}
}
