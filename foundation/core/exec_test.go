package core

import (
	"strings"
	"testing"
)

func TestMachineExec(t *testing.T) {
	client := expectRPC(t, "machine.exec", `{"on":"core-id","cwd":"dir with spaces","argv":["hcr","a b","$(echo hi)","","--"],"timeout":30}`, `{"jsonrpc":"2.0","id":1,"result":{"code":3,"stdout":"b2s=","stderr":"ZXJy"}}`)
	got, err := client.Exec(t.Context(), "core-id", "dir with spaces", []string{"hcr", "a b", "$(echo hi)", "", "--"})
	if err != nil || got.Code == nil || *got.Code != 3 || string(got.Stdout) != "ok" || string(got.Stderr) != "err" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestMachineExecErrors(t *testing.T) {
	for _, tc := range []struct{ name, result, want string }{
		{"timeout", `{"timed_out":true,"code":null}`, "timed out"},
		{"signal", `{"signal":15}`, "signal 15"},
		{"truncated", `{"code":0,"truncated":true}`, "truncated"},
		{"missing", `{"code":null}`, "exit code"},
		{"encoding", `{"code":0,"stdout":"@bad"}`, "base64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := expectRPC(t, "machine.exec", `{"on":"a","argv":["hcr"],"timeout":30}`, `{"jsonrpc":"2.0","id":1,"result":`+tc.result+`}`)
			if _, err := client.Exec(t.Context(), "a", "", []string{"hcr"}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestIdentity(t *testing.T) {
	for _, id := range []string{"abc", ""} {
		client := expectRPC(t, "hello", `{}`, `{"jsonrpc":"2.0","id":1,"result":{"core":{"id":"`+id+`"}}}`)
		got, err := client.Identity(t.Context())
		if got != id || (err != nil) != (id == "") {
			t.Fatalf("got %q %v", got, err)
		}
	}
}
