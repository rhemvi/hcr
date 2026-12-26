package runner

import (
	"strings"
	"testing"

	"github.com/rhemvi/hcr/foundation/core"
)

func TestSubmissionReceipt(t *testing.T) {
	const valid = `{"name":"hcr-run-0123456789abcdef01234567","address":"t1a"}`
	code := 0
	result := core.ExecResult{Code: &code, Stdout: []byte(valid)}
	got, err := parseSubmission("mini", result)
	if err != nil || got.Address != "mini/t1a" || got.Name != "hcr-run-0123456789abcdef01234567" {
		t.Fatal(got, err)
	}
	for _, bad := range []string{"", "{}", valid + valid, strings.Replace(valid, "t1a", "other/t1a", 1), strings.Replace(valid, "t1a", `t1\u001b[0m`, 1), strings.Replace(valid, "01234567", "\u200b", 1)} {
		result.Stdout = []byte(bad)
		if _, err := parseSubmission("mini", result); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	code = 1
	result.Stdout = []byte(valid)
	result.Stderr = []byte("bad \x1b[31m\nmessage\u202e")
	if _, err := parseSubmission("mini", result); err == nil || strings.ContainsAny(err.Error(), "\x1b\n\u202e") || !strings.Contains(err.Error(), "message") {
		t.Fatal(err)
	}
}
