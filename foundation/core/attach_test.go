package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

func testFrame(channel uint32, kind byte, data string) []byte {
	frame := make([]byte, 9+len(data))
	binary.LittleEndian.PutUint32(frame[:4], channel)
	frame[4] = kind
	binary.LittleEndian.PutUint32(frame[5:], uint32(len(data)))
	copy(frame[9:], data)
	return frame
}

func readTestFrame(t *testing.T, r io.Reader, channel uint32, kind byte) []byte {
	t.Helper()
	var header [9]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		t.Fatal(err)
	}
	size := binary.LittleEndian.Uint32(header[5:])
	if binary.LittleEndian.Uint32(header[:4]) != channel || header[4] != kind || size > 1<<20 {
		t.Fatalf("unexpected frame %x; want channel %d kind %d", header, channel, kind)
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func pipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	input, keys, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		keys.Close()
		input.Close()
	})
	return input, keys
}

func startAttach(t *testing.T, ctx context.Context, input *os.File, output io.Writer) (net.Conn, func() error) {
	t.Helper()
	client, listener := listen(t)
	result := make(chan error, 1)
	go func() { result <- client.Attach(ctx, "t7", input, output) }()
	conn := accept(t, listener)
	r := bufio.NewReader(conn)
	line, err := r.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var hello struct {
		ID     int
		Method string
		Params struct{ Framed bool }
	}
	if err := json.Unmarshal(line, &hello); err != nil || hello.Method != "hello" || !hello.Params.Framed || hello.ID != 1 {
		t.Fatalf("bad hello request: %s", line)
	}
	if _, err := io.WriteString(conn, `{"jsonrpc":"2.0","id":1,"result":{"framed":true}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	request := readTestFrame(t, r, 0, 0)
	var attach struct {
		ID     int
		Method string
		Params struct {
			Terminal            string
			History, Cols, Rows int
			Observe             bool
			ResizeNotifications bool `json:"resize_notifications"`
		}
	}
	if err := json.Unmarshal(request, &attach); err != nil {
		t.Fatal(err)
	}
	p := attach.Params
	_, screen := output.(observer)
	if p.ResizeNotifications != (screen && input == nil) {
		t.Fatalf("unexpected resize subscription %s", request)
	}
	if attach.ID != 2 || attach.Method != "terminal.attach" || p.Terminal != "t7" || p.History < 1 || p.Rows <= 0 || p.Cols <= 0 || p.Observe != (input == nil) {
		t.Fatalf("bad attach request: %s", request)
	}
	return conn, func() error {
		t.Helper()
		select {
		case err := <-result:
			return err
		case <-time.After(2 * time.Second):
			t.Fatal("attach did not return")
			return nil
		}
	}
}

func paint(t *testing.T, conn net.Conn) {
	t.Helper()
	reply := testFrame(0, 0, `{"jsonrpc":"2.0","id":2,"result":{"channel":513}}`)
	if _, err := conn.Write(append(reply, testFrame(513, 0, "initial\r\n")...)); err != nil {
		t.Fatal(err)
	}
	if got := readTestFrame(t, conn, 513, 1); !bytes.Equal(got, []byte{9, 0, 0, 0}) {
		t.Fatalf("first paint credit = %x", got)
	}
}

func TestAttachObserve(t *testing.T) {
	var output bytes.Buffer
	conn, wait := startAttach(t, t.Context(), nil, &output)
	paint(t, conn)
	if _, err := conn.Write(testFrame(513, 0, "live\x00")); err != nil {
		t.Fatal(err)
	}
	if got := readTestFrame(t, conn, 513, 1); !bytes.Equal(got, []byte{5, 0, 0, 0}) {
		t.Fatalf("live credit = %x", got)
	}
	if _, err := conn.Write(testFrame(513, 2, `{"reason":"exited","exit_code":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := wait(); err != nil || output.String() != "initial\r\nlive\x00" {
		t.Fatalf("Attach = %v, output = %q", err, output.String())
	}
}

func TestAttachDetach(t *testing.T) {
	input, keys := pipe(t)
	conn, wait := startAttach(t, t.Context(), input, io.Discard)
	paint(t, conn)
	if _, err := keys.WriteString("echo\r\x1dignored"); err != nil {
		t.Fatal(err)
	}
	if got := readTestFrame(t, conn, 513, 0); string(got) != "echo\r" {
		t.Fatalf("keys = %q", got)
	}
	if got := readTestFrame(t, conn, 513, 2); len(got) != 0 {
		t.Fatalf("close payload = %q", got)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
}

func TestAttachCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	input, _ := pipe(t)
	conn, wait := startAttach(t, ctx, input, io.Discard)
	paint(t, conn)
	cancel()
	if err := wait(); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Attach = %v", err)
	}
	if _, err := input.Stat(); err != nil {
		t.Fatalf("input closed by Attach: %v", err)
	}
}

func TestAttachFinished(t *testing.T) {
	conn, wait := startAttach(t, t.Context(), nil, io.Discard)
	if _, err := conn.Write(testFrame(0, 0, `{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"exited","data":{"kind":"finished"}}}`)); err != nil {
		t.Fatal(err)
	}
	var failure *RPCError
	if err := wait(); !errors.As(err, &failure) || failure.Kind != "finished" {
		t.Fatalf("Attach error = %v", err)
	}
}

type observedGrid struct {
	bytes.Buffer
	dimensions [2]int
}

func (g *observedGrid) Resize(cols, rows int) error {
	g.dimensions = [2]int{cols, rows}
	return nil
}

func TestObserveGrid(t *testing.T) {
	for _, mode := range []string{"resize", "malformed", "unsupported"} {
		t.Run(mode, func(t *testing.T) {
			grid := new(observedGrid)
			conn, wait := startAttach(t, t.Context(), nil, grid)
			reply := `{"jsonrpc":"2.0","id":2,"result":{"channel":513,"resize_notifications":true}}`
			if mode == "unsupported" {
				reply = `{"jsonrpc":"2.0","id":2,"result":{"channel":513}}`
			}
			if _, err := conn.Write(testFrame(0, 0, reply)); err != nil {
				t.Fatal(err)
			}
			if mode == "unsupported" {
				if err := wait(); err == nil {
					t.Fatal("unconfirmed resize notifications")
				}
				return
			}
			size := "\x40\x01\x15\x00"
			if mode == "malformed" {
				size = size[:3]
			}
			if _, err := conn.Write(testFrame(513, frameResize, size)); err != nil {
				t.Fatal(err)
			}
			if mode == "malformed" {
				if err := wait(); err == nil {
					t.Fatal("accepted truncated resize")
				}
				return
			}
			if _, err := conn.Write(testFrame(513, frameData, "paint")); err != nil {
				t.Fatal(err)
			}
			if got := readTestFrame(t, conn, 513, frameCredit); !bytes.Equal(got, []byte{5, 0, 0, 0}) {
				t.Fatalf("wrong credit: %v", got)
			}
			if _, err := conn.Write(testFrame(513, frameClose, "")); err != nil {
				t.Fatal(err)
			}
			if err := wait(); err != nil || grid.dimensions != [2]int{320, 21} || grid.String() != "paint" {
				t.Fatalf("grid %+v, err %v", grid, err)
			}
		})
	}
}
