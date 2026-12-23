package core

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"reflect"
	"testing"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func TestAttachTTY(t *testing.T) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no PTY available: %v", err)
	}
	t.Cleanup(func() { master.Close() })
	fd := int(master.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close() })
	state := func() *term.State {
		t.Helper()
		s, err := term.GetState(int(tty.Fd()))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	resize := func(cols, rows uint16) {
		t.Helper()
		if err := unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Col: cols, Row: rows}); err != nil {
			t.Fatal(err)
		}
	}
	resize(100, 30)
	before := state()
	conn, wait := startAttach(t, t.Context(), tty, io.Discard)
	paint(t, conn)
	if reflect.DeepEqual(before, state()) {
		t.Fatal("terminal did not enter raw mode")
	}
	resize(300, 41)
	if err := unix.Kill(os.Getpid(), unix.SIGWINCH); err != nil {
		t.Fatal(err)
	}
	if got := readTestFrame(t, conn, 513, 3); !bytes.Equal(got, []byte{44, 1, 41, 0}) {
		t.Fatalf("resize = %x", got)
	}
	if _, err := conn.Write(testFrame(513, 2, `{"reason":"exited","exit_code":0}`)); err != nil {
		t.Fatal(err)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, state()) {
		t.Fatal("terminal state was not restored")
	}
}
