package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

const (
	frameData byte = iota
	frameCredit
	frameClose
	frameResize
)

const maxFrame = 16 << 20

var errStreamEnded = errors.New("attach stream ended")

type observer interface {
	io.Writer
	Resize(cols, rows int) error
}

type attachParams struct {
	ResizeNotifications bool   `json:"resize_notifications,omitempty"`
	Terminal            string `json:"terminal"`
	Caller              string `json:"caller,omitempty"`
	Cols                int    `json:"cols"`
	Rows                int    `json:"rows"`
	History             int    `json:"history"`
	Observe             bool   `json:"observe"`
}

type stream struct {
	conn    net.Conn
	reader  *bufio.Reader
	channel uint32
	mu      sync.Mutex
}

func (c Client) Attach(ctx context.Context, address string, input *os.File, output io.Writer) (err error) {
	params := attachParams{Terminal: address, Caller: os.Getenv("HC_TERMINAL_ID"), Cols: 80, Rows: 24, History: 10000, Observe: input == nil}
	if _, ok := output.(observer); input == nil && ok {
		params.ResizeNotifications = true
		params.History = 100
	}
	var resize chan os.Signal
	if input != nil && term.IsTerminal(int(input.Fd())) {
		resize = make(chan os.Signal, 1)
		signal.Notify(resize, unix.SIGWINCH)
		defer signal.Stop(resize)
		params.Cols, params.Rows, err = term.GetSize(int(input.Fd()))
		if err != nil {
			return fmt.Errorf("terminal size: %w", err)
		}
	}

	dialer := net.Dialer{Timeout: queryTimeout}
	conn, err := dialer.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return fmt.Errorf("terminal.attach: %w", err)
	}
	defer conn.Close()
	session, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(session, func() { conn.Close() })
	defer stop()

	s := stream{conn: conn, reader: bufio.NewReader(conn)}
	if err := s.open(params); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if input == nil {
		err := s.receive(output)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	fd := int(input.Fd())
	if resize != nil {
		state, err := term.MakeRaw(fd)
		if err != nil {
			return fmt.Errorf("terminal raw mode: %w", err)
		}
		defer func() { err = errors.Join(err, term.Restore(fd, state)) }()
	}

	wake, interrupt, err := os.Pipe()
	if err != nil {
		return err
	}
	defer wake.Close()
	var workers sync.WaitGroup
	workers.Go(func() {
		if err := s.keys(input, wake); err != nil {
			cancel(err)
		}
	})
	if resize != nil {
		workers.Go(func() {
			for {
				select {
				case <-session.Done():
					return
				case <-resize:
					if err := s.resize(fd); err != nil {
						cancel(err)
						return
					}
				}
			}
		})
	}
	if err := s.receive(output); err != nil {
		cancel(err)
	} else {
		cancel(errStreamEnded)
	}
	interrupt.Close()
	workers.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if cause := context.Cause(session); cause != errStreamEnded {
		return cause
	}
	return nil
}

func (s *stream) open(params attachParams) error {
	if err := s.conn.SetDeadline(time.Now().Add(queryTimeout)); err != nil {
		return err
	}
	type hello struct {
		Framed bool `json:"framed"`
	}
	mode, err := plain[hello](s.conn, s.reader, "hello", hello{Framed: true})
	if err != nil {
		return err
	}
	if !mode.Framed {
		return fmt.Errorf("hello: Core did not enable framed mode")
	}
	req := request{JSONRPC: "2.0", ID: 2, Method: "terminal.attach", Params: params}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if err := s.send(frameData, payload); err != nil {
		return err
	}
	kind, payload, err := s.read(payload)
	if err != nil {
		return err
	}
	if kind != frameData {
		return fmt.Errorf("terminal.attach: unexpected response frame %d", kind)
	}
	type result struct {
		Channel             uint32 `json:"channel"`
		ResizeNotifications bool   `json:"resize_notifications"`
	}
	reply, err := decode[result](req, payload)
	if err != nil {
		return err
	}
	if reply.Channel == 0 {
		return fmt.Errorf("terminal.attach: missing stream channel")
	}
	if params.ResizeNotifications && !reply.ResizeNotifications {
		return errors.New("terminal.attach: resize notifications unavailable")
	}
	s.channel = reply.Channel
	return s.conn.SetDeadline(time.Time{})
}

func (s *stream) read(buf []byte) (byte, []byte, error) {
	var header [9]byte
	if _, err := io.ReadFull(s.reader, header[:]); err != nil {
		return 0, nil, fmt.Errorf("terminal.attach frame: %w", err)
	}
	if channel := binary.LittleEndian.Uint32(header[:4]); channel != s.channel {
		return 0, nil, fmt.Errorf("terminal.attach: unexpected channel %d", channel)
	}
	size := binary.LittleEndian.Uint32(header[5:])
	if size > maxFrame {
		return 0, nil, fmt.Errorf("terminal.attach: frame too large (%d bytes)", size)
	}
	if uint32(cap(buf)) < size {
		buf = make([]byte, size)
	}
	buf = buf[:size]
	if _, err := io.ReadFull(s.reader, buf); err != nil {
		return 0, nil, fmt.Errorf("terminal.attach payload: %w", err)
	}
	return header[4], buf, nil
}

func (s *stream) send(kind byte, payload []byte) error {
	var header [9]byte
	binary.LittleEndian.PutUint32(header[:4], s.channel)
	header[4] = kind
	binary.LittleEndian.PutUint32(header[5:], uint32(len(payload)))
	frame := net.Buffers{header[:], payload}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := frame.WriteTo(s.conn)
	return err
}

func (s *stream) receive(output io.Writer) error {
	var buf []byte
	for {
		kind, payload, err := s.read(buf)
		if err != nil {
			return err
		}
		buf = payload
		switch kind {
		case frameData:
			n, err := output.Write(payload)
			if err != nil {
				return err
			}
			if n != len(payload) {
				return io.ErrShortWrite
			}
			var credit [4]byte
			binary.LittleEndian.PutUint32(credit[:], uint32(n))
			if err := s.send(frameCredit, credit[:]); err != nil {
				return err
			}
		case frameResize:
			screen, ok := output.(observer)
			if !ok || len(payload) != 4 {
				return errors.New("terminal.attach: invalid resize frame")
			}
			cols, rows := binary.LittleEndian.Uint16(payload), binary.LittleEndian.Uint16(payload[2:])
			if err := screen.Resize(int(cols), int(rows)); err != nil {
				return err
			}
		case frameClose:
			return nil
		}
	}
}

func (s *stream) resize(fd int) error {
	cols, rows, err := term.GetSize(fd)
	if err != nil {
		return err
	}
	var size [4]byte
	binary.LittleEndian.PutUint16(size[:2], uint16(cols))
	binary.LittleEndian.PutUint16(size[2:], uint16(rows))
	return s.send(frameResize, size[:])
}

// Poll a private pipe alongside stdin so a server close never strands a reader on the caller's terminal.
func (s *stream) keys(input, wake *os.File) error {
	fds := []unix.PollFd{{Fd: int32(input.Fd()), Events: unix.POLLIN}, {Fd: int32(wake.Fd()), Events: unix.POLLIN}}
	var keys [4096]byte
	for {
		if _, err := unix.Poll(fds, -1); err == unix.EINTR {
			continue
		} else if err != nil {
			return err
		}
		if fds[1].Revents != 0 {
			return nil
		}
		n, err := input.Read(keys[:])
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		detach := bytes.IndexByte(keys[:n], 0x1d)
		if detach >= 0 {
			n = detach
		}
		if n != 0 {
			if err := s.send(frameData, keys[:n]); err != nil {
				return err
			}
		}
		if detach >= 0 {
			if err := s.send(frameClose, nil); err != nil {
				return err
			}
			return errStreamEnded
		}
	}
}
