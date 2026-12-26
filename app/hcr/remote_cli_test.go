package main

import (
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/rhemvi/hcr/foundation/core"
)

func TestRemoteCommandScope(t *testing.T) {
	for _, command := range []string{
		"--on=", "--on --detach build", "--on=mini --on=work build --detach",
		"--on mini", "--on mini run --detach", "--on mini build", "--on mini restart",
		"--on mini restart a b", "--on mini restart a --detach", "--on mini restart a -- b",
		"--on mini down --detach", "--on mini kill-all", "--on mini kill t1", "--on mini attach t1",
		"--on mini clean-history --all", "--on mini ls", "--on mini --list", "--on mini --init",
		"--on mini task --detach --watch", "--on mini task --detach --status",
		"--on mini task --detach --dry", "--on mini task --detach -t -", "--on mini task --detach --global",
	} {
		t.Run(command, func(t *testing.T) {
			err := runCLI(t.Context(), strings.Fields(command), func() (core.Client, error) {
				t.Fatal("unexpected Core connection")
				return core.Client{}, nil
			}, "")
			if err == nil {
				t.Fatal("unexpectedly accepted")
			}
		})
	}
}

func TestRemoteArguments(t *testing.T) {
	argv := []string{"run", "restart", "--on=mini", "--detach", "-d", "some dir", "-f", "--color=false", "--trusted-hosts=a,b", "--trusted-hosts=c", "VAR=a b", "--", "--on", "other", "-d", "a b", ""}
	o, err := parse(argv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err = o.validateRemote(); err != nil {
		t.Fatal(err)
	}
	want := []string{"--detach=true", "--force=true", "--color=false", "--trusted-hosts=a,b", "--trusted-hosts=c", "run", "restart", "VAR=a b", "--", "--on", "other", "-d", "a b", ""}
	if o.on != "mini" || o.inv.Dir != "some dir" || !slices.Equal(o.forward, want) {
		t.Fatalf("got %q %q %q", o.on, o.inv.Dir, o.forward)
	}
	local, err := parse([]string{"task", "--", "--on", "other"}, io.Discard)
	if err != nil || local.on != "" || local.forward != nil || !slices.Equal(local.inv.Extra, []string{"--on", "other"}) {
		t.Fatalf("local parse changed: %+v %v", local, err)
	}
}
