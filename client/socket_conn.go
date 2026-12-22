package client

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
	"github.com/taybart/log"
	"github.com/taybart/rest/request"
)

// dialSocket connects to the socket s describes (its url, origin, headers and
// cookies), and returns the connection and what arg asks for (see
// request.Socket.Build).
func (c *Client) dialSocket(s request.Socket, arg string) (*websocket.Conn, request.SocketAction, error) {
	dialer, action, err := s.Build(arg, c.Config)
	if err != nil {
		return nil, action, err
	}
	headers := http.Header{}
	for _, h := range s.Headers {
		k, v, ok := strings.Cut(h, ":")
		if !ok {
			return nil, action, fmt.Errorf("socket header %q: expected \"Name: value\"", h)
		}
		headers.Add(strings.TrimSpace(k), strings.TrimSpace(v))
	}
	headers.Set("User-Agent", c.Config.UserAgent)
	if s.Origin != "" {
		headers.Set("Origin", s.Origin)
	}
	conn, res, err := dialer.Dial(s.U.String(), headers)
	if err != nil {
		if res != nil {
			return nil, action, fmt.Errorf("connecting to %s: %w (status %d)", s.U, err, res.StatusCode)
		}
		return nil, action, fmt.Errorf("connecting to %s: %w", s.U, err)
	}
	return conn, action, nil
}

// SocketConn is a websocket connection for scripts (rest.socket in a cli):
// messages are sent when asked, and received in the background, to be read
// with Recv (or printed as they arrive, see Print).
type SocketConn struct {
	s     request.Socket
	conn  *websocket.Conn
	write sync.Mutex
	// print prints messages as they arrive instead of keeping them for Recv
	print bool
	out   io.Writer

	msgs chan []byte
	// closed is closed when the connection is, after which err says why
	closed chan struct{}
	err    error
}

// ErrRecvTimeout is returned by Recv when no message arrived in time.
var ErrRecvTimeout = errors.New("timeout")

// DialSocketConn connects to s. With print, messages are printed to out as
// they arrive (like `rest -S` does), instead of being kept for Recv.
func (c *Client) DialSocketConn(s request.Socket, print bool, out io.Writer) (*SocketConn, error) {
	conn, _, err := c.dialSocket(s, "")
	if err != nil {
		return nil, err
	}
	sc := &SocketConn{
		s:      s,
		conn:   conn,
		print:  print,
		out:    out,
		msgs:   make(chan []byte, 1024),
		closed: make(chan struct{}),
	}
	go sc.read()
	return sc, nil
}

func (sc *SocketConn) read() {
	defer close(sc.closed)
	for {
		_, msg, err := sc.conn.ReadMessage()
		if err != nil {
			var ce *websocket.CloseError
			switch {
			case errors.As(err, &ce) && ce.Code == websocket.CloseNormalClosure:
				sc.err = errors.New("closed")
			case errors.As(err, &ce):
				sc.err = fmt.Errorf("closed: %d %s", ce.Code, ce.Text)
			default:
				sc.err = fmt.Errorf("closed: %w", err)
			}
			return
		}
		if sc.print {
			// \r\n: the cli's prompt puts the terminal in raw mode
			fmt.Fprintf(sc.out, "\r%s< %s%s\r\n", log.Yellow, msg, log.Reset)
			continue
		}
		select {
		case sc.msgs <- msg:
		default:
			// nobody's reading: drop the oldest
			select {
			case <-sc.msgs:
			default:
			}
			sc.msgs <- msg
		}
	}
}

// Send sends data as a text frame, or a binary one if it isn't utf-8.
func (sc *SocketConn) Send(data []byte) error {
	select {
	case <-sc.closed:
		return sc.err
	default:
	}
	typ := websocket.TextMessage
	if !utf8.Valid(data) {
		typ = websocket.BinaryMessage
	}
	sc.write.Lock()
	defer sc.write.Unlock()
	return sc.conn.WriteMessage(typ, data)
}

// Entry returns the socket block's playbook entry name.
func (sc *SocketConn) Entry(name string) ([]byte, error) {
	pb, ok := sc.s.Playbook[name]
	if !ok {
		return nil, fmt.Errorf("no such playbook entry: %s", name)
	}
	return []byte(pb), nil
}

// RunOrder sends the socket block's run order, waiting its delay after each
// entry ("noop" only waits).
func (sc *SocketConn) RunOrder() error {
	if sc.s.Run == nil || len(sc.s.Run.Order) == 0 {
		return errors.New("the socket block has no run order")
	}
	var delay time.Duration
	if sc.s.Run.Delay != "" {
		var err error
		if delay, err = time.ParseDuration(sc.s.Run.Delay); err != nil {
			return fmt.Errorf("socket run delay: %w", err)
		}
	}
	for _, name := range sc.s.Run.Order {
		if name != "noop" {
			data, err := sc.Entry(name)
			if err != nil {
				return err
			}
			if err := sc.Send(data); err != nil {
				return err
			}
		}
		time.Sleep(delay)
	}
	return nil
}

// Recv returns the next message, waiting up to timeout for it (forever if
// timeout is 0). Messages that arrived before the connection closed are
// still returned, then the reason it closed.
func (sc *SocketConn) Recv(timeout time.Duration) ([]byte, error) {
	if sc.print {
		return nil, errors.New("messages are printed (print = true), not kept for recv")
	}
	select {
	case msg := <-sc.msgs:
		return msg, nil
	default:
	}
	var after <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		after = t.C
	}
	select {
	case msg := <-sc.msgs:
		return msg, nil
	case <-sc.closed:
		select {
		case msg := <-sc.msgs:
			return msg, nil
		default:
			return nil, sc.err
		}
	case <-after:
		return nil, ErrRecvTimeout
	}
}

// Close closes the connection (normal closure), waiting a little for the
// server's answer. Closing twice is fine.
func (sc *SocketConn) Close() error {
	select {
	case <-sc.closed:
		return nil
	default:
	}
	sc.write.Lock()
	err := sc.conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
		time.Now().Add(time.Second))
	sc.write.Unlock()
	select {
	case <-sc.closed:
	case <-time.After(time.Second):
	}
	sc.conn.Close()
	<-sc.closed
	return err
}
