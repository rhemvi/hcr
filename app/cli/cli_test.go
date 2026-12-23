package cli

import (
	"io"
	"slices"
	"testing"
)

func TestDetachedInvocation(t *testing.T) {
	o, err := parse([]string{"backend", "--detach", "-d", "/tmp/project with spaces", "NAME=test", "--", "--flag", "two words"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !o.detach || o.inv.Dir != "/tmp/project with spaces" || !slices.Equal(o.inv.Args, []string{"backend", "NAME=test"}) || !slices.Equal(o.inv.Extra, []string{"--flag", "two words"}) {
		t.Fatal(o)
	}
}
