package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
	"github.com/taybart/log"
	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/luaconv"
	"github.com/taybart/midnight/pages"
	restlua "github.com/taybart/rest/lua"
)

// Websocket handlers are handlers with `ws`: true echoes messages, a script
// runs before the upgrade (after middleware and expect) and returns either a
// response table, which refuses the connection, or its callbacks:
//
//	return {
//	  open    = ws -> { ws:subscribe('news') },
//	  message = (ws, msg) -> { ws:send(msg) },
//	  close   = (ws, code, reason) -> { },
//	}
//
// Each connection has its own lua state, which its callbacks run in, one at a
// time (on the goroutine reading the connection). Anything else reaches a
// connection through topics: rest.ws.publish, from any script of the server,
// queues a message on every connection subscribed to the topic (w/o running
// any of their lua).

const (
	// how many messages can wait for a slow client before publish drops it
	wsQueueSize = 256
	// the biggest message a client can send
	wsMaxMessage   = 1 << 20
	wsWriteTimeout = 10 * time.Second
	// a connection that doesn't answer pings for this long is closed
	wsPongTimeout  = 60 * time.Second
	wsPingInterval = 25 * time.Second
)

// wsHub has the connections subscribed to each topic (its zero value works).
type wsHub struct {
	mu     sync.Mutex
	topics map[string]map[*wsConn]bool
}

func (h *wsHub) subscribe(c *wsConn, topic string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.gone { // (ex. in its close callback, nothing would unsubscribe it)
		return
	}
	if h.topics == nil {
		h.topics = map[string]map[*wsConn]bool{}
	}
	if h.topics[topic] == nil {
		h.topics[topic] = map[*wsConn]bool{}
	}
	h.topics[topic][c] = true
	c.topics[topic] = true
}

func (h *wsHub) unsubscribe(c *wsConn, topic string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.drop(c, topic)
}

// drop unsubscribes c (the hub is locked)
func (h *wsHub) drop(c *wsConn, topic string) {
	delete(c.topics, topic)
	delete(h.topics[topic], c)
	if len(h.topics[topic]) == 0 {
		delete(h.topics, topic)
	}
}

// remove unsubscribes c from everything, for good
func (h *wsHub) remove(c *wsConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c.gone = true
	for topic := range c.topics {
		h.drop(c, topic)
	}
}

// publish queues msg on the topic's connections, and returns how many. It
// never waits: a connection whose queue is full is closed.
func (h *wsHub) publish(topic string, msg wsMessage) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for c := range h.topics[topic] {
		select {
		case c.out <- msg:
			n++
		default:
			log.Warnf("[ws] closing a connection that isn't keeping up (topic %s)\n", topic)
			c.conn.Close() // (its reader cleans up)
		}
	}
	return n
}

type wsMessage struct {
	typ  int
	data []byte
}

type wsConn struct {
	conn *websocket.Conn
	hub  *wsHub
	out  chan wsMessage
	// closed once the reader is done, and once the writer is
	readDone, writeDone chan struct{}
	// set by ws:close, after it nothing is sent and no callback but close runs
	closing atomic.Bool
	// what it was closed w/ (only used by the reader's goroutine, w/ callbacks)
	closeCode   int
	closeReason string
	// guarded by hub.mu
	topics map[string]bool
	gone   bool
}

func newWSConn(conn *websocket.Conn, hub *wsHub) *wsConn {
	return &wsConn{
		conn:      conn,
		hub:       hub,
		out:       make(chan wsMessage, wsQueueSize),
		readDone:  make(chan struct{}),
		writeDone: make(chan struct{}),
		topics:    map[string]bool{},
	}
}

// send queues a message, waiting for room (only for the connection's own
// callbacks, see publish). False if the connection is closed.
func (c *wsConn) send(msg wsMessage) bool {
	if c.closing.Load() {
		return false
	}
	select {
	case <-c.readDone:
		return false
	case <-c.writeDone:
		return false
	default:
	}
	select {
	case c.out <- msg:
		return true
	case <-c.writeDone:
		return false
	}
}

// close closes the connection once what's queued is sent
func (c *wsConn) close(code int, reason string) {
	if c.closing.Load() {
		return
	}
	c.closeCode, c.closeReason = code, reason
	c.send(wsMessage{websocket.CloseMessage, websocket.FormatCloseMessage(code, reason)})
	c.closing.Store(true)
	c.hub.remove(c)
}

// write sends what's queued, and pings, until the connection closes
func (c *wsConn) write() {
	ping := time.NewTicker(wsPingInterval)
	defer func() {
		ping.Stop()
		close(c.writeDone)
		c.conn.Close() // (ends the reader too)
	}()
	for {
		msg := wsMessage{typ: websocket.PingMessage}
		select {
		case <-c.readDone:
			return
		case <-ping.C:
		case msg = <-c.out:
		}
		c.conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
		if err := c.conn.WriteMessage(msg.typ, msg.data); err != nil {
			return
		}
		if msg.typ == websocket.CloseMessage {
			// the client answers w/ its own, which ends the reader
			select {
			case <-c.readDone:
			case <-time.After(wsWriteTimeout):
			}
			return
		}
	}
}

// read calls onMessage w/ each message until the connection closes, and
// returns the close code and reason
func (c *wsConn) read(onMessage func([]byte)) (int, string) {
	c.conn.SetReadLimit(wsMaxMessage)
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(wsPongTimeout))
	})
	for {
		c.conn.SetReadDeadline(time.Now().Add(wsPongTimeout))
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			if c.closing.Load() { // (clients only answer w/ the code)
				return c.closeCode, c.closeReason
			}
			if closed := (*websocket.CloseError)(nil); errors.As(err, &closed) {
				return closed.Code, closed.Text
			}
			return websocket.CloseAbnormalClosure, ""
		}
		if !c.closing.Load() {
			onMessage(data)
		}
	}
}

// wsCallbacks are what a ws script returned (each can be nil)
type wsCallbacks struct {
	open, message, close *lua.LFunction
}

// mapWSCallbacks reads the callbacks, false if it's a response instead
func mapWSCallbacks(l *lua.LState, v lua.LValue) (wsCallbacks, bool, error) {
	cbs := wsCallbacks{}
	if _, isElement, err := pages.MarkupElement(l, v); err != nil || isElement {
		return cbs, false, err
	}
	tbl, ok := v.(*lua.LTable)
	if !ok {
		return cbs, false, fmt.Errorf("ws must return a table of open, message, and close callbacks, or a response table%s", returnedHint(v))
	}
	if l.GetField(tbl, "status") != lua.LNil {
		return cbs, false, nil
	}
	var err error
	tbl.ForEach(func(k, v lua.LValue) {
		fn, isFn := v.(*lua.LFunction)
		switch k.String() {
		case "open":
			cbs.open = fn
		case "message":
			cbs.message = fn
		case "close":
			cbs.close = fn
		default:
			err = fmt.Errorf("ws returned %q, expected open, message, and close callbacks (or a response table, w/ a status)", k.String())
			return
		}
		if !isFn {
			err = fmt.Errorf("ws: %s must be a function, got a %s", k.String(), v.Type())
		}
	})
	if err == nil && cbs == (wsCallbacks{}) {
		err = errors.New("ws returned an empty table, expected open, message, or close callbacks")
	}
	return cbs, true, err
}

// HandleWS serves a websocket handler (see the top of this file).
func (s *Server) HandleWS(handler *Handler) http.HandlerFunc {
	echo := s.HandleWSEcho("*")
	return func(w http.ResponseWriter, r *http.Request) {
		upgrader := s.upgrader()
		if !websocket.IsWebSocketUpgrade(r) {
			upgrader.Upgrade(w, r, nil) // (writes the error)
			return
		}
		l := restlua.NewState()
		var stopRequests func()
		closeState := sync.OnceFunc(func() {
			if stopRequests != nil {
				stopRequests()
			}
			l.Close()
		})
		defer closeState()

		cbs, res, refused, err := s.runWSScript(l, handler, r, &stopRequests)
		if err != nil {
			log.Error(err)
			var large bool
			if res, large = tooLarge(err); !large {
				res = Response{Status: http.StatusInternalServerError}
			}
			refused = true
			if s.dev != nil && !large {
				res = s.dev.errorResponse(r, err)
			}
		}
		if refused {
			writeHandlerResponse(w, res)
			return
		}
		if handler.WSFn == "" {
			closeState()
			echo(w, r)
			return
		}

		if !s.Config.Quiet {
			log.Infof("%s %s [ws]\n", r.Method, r.URL.Path)
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			log.Error(err)
			return
		}
		c := newWSConn(conn, &s.ws)
		go c.write()
		stop := sync.OnceFunc(func() {
			c.hub.remove(c)
			close(c.readDone)
		})
		defer stop()

		ws := newWSValue(l, c)
		call := func(fn *lua.LFunction, args ...lua.LValue) {
			if fn == nil {
				return
			}
			if err := l.CallByParam(lua.P{Fn: fn, Protect: true}, append([]lua.LValue{ws}, args...)...); err != nil {
				log.Errorf("[ws] %s: %v\n", r.URL.Path, err)
				c.close(websocket.CloseInternalServerErr, "")
			}
		}
		call(cbs.open)
		if cbs.message == nil && cbs.close == nil {
			// it only gets what's published: no lua runs anymore, so the
			// connection doesn't need to keep its state
			closeState()
			l, ws, cbs = nil, nil, wsCallbacks{}
		}
		code, reason := c.read(func(data []byte) {
			if cbs.message != nil {
				call(cbs.message, wsIncoming(l, data))
			}
		})
		stop()
		call(cbs.close, lua.LNumber(code), lua.LString(reason))
	}
}

// runWSScript runs the handler's middleware, expect, and ws script, true if
// one of them refused the connection (w/ the response). stop is set to what
// setupRequest returns, to call when l is done: its callbacks still use it.
func (s *Server) runWSScript(l *lua.LState, handler *Handler, r *http.Request, stop *func()) (cbs wsCallbacks, res Response, refused bool, err error) {
	if err := restlua.RegisterModules(l); err != nil {
		return cbs, res, false, err
	}
	if *stop, err = s.setupRequest(l, r, ""); err != nil {
		return cbs, res, false, err
	}
	if res, refused, err = s.runMiddleware(l, handler); err != nil || refused {
		return cbs, res, refused, err
	}
	if err := ValidateRequest(handler.Expect, r); err != nil {
		log.Warnf("%s %s: %v\n", r.Method, r.URL.Path, err)
		return cbs, validationResponse(err), true, nil
	}
	if handler.WSFn == "" {
		return cbs, res, false, nil
	}
	l.SetTop(0)
	if err := execute(l, handler.WSFn, handler.Lang); err != nil {
		return cbs, res, false, err
	}
	returned := l.Get(-1)
	cbs, accepted, err := mapWSCallbacks(l, returned)
	if err != nil || accepted {
		return cbs, res, false, err
	}
	res, err = mapLuaResult(l, returned)
	return cbs, res, true, err
}

func (s *Server) upgrader() *websocket.Upgrader {
	upgrader := &websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
	}
	if s.Config.Cors {
		upgrader.CheckOrigin = func(r *http.Request) bool { return true }
	}
	return upgrader
}

// wsIncoming is a client's message for lua: a table for a json object or
// array, otherwise the message as is (a string)
func wsIncoming(l *lua.LState, data []byte) lua.LValue {
	if len(data) > 0 && (data[0] == '{' || data[0] == '[') {
		var v any
		if json.Unmarshal(data, &v) == nil {
			return luaconv.FromGo(l, v)
		}
	}
	return lua.LString(data)
}

// wsOutgoing is the message for arg n: strings are sent as is, markup
// elements as html, and tables as json
func wsOutgoing(l *lua.LState, n int) wsMessage {
	var data []byte
	switch v := l.CheckAny(n).(type) {
	case lua.LString:
		data = []byte(v)
	case lua.LNumber, lua.LBool:
		data = []byte(v.String())
	case *lua.LTable:
		html, isElement, err := renderFragment(l, v)
		if err == nil && !isElement {
			data, err = luaconv.EncodeJSON(v)
		} else {
			data = []byte(html)
		}
		if err != nil {
			l.ArgError(n, err.Error())
		}
	default:
		l.ArgError(n, "expected a string, table, or markup element, got "+v.Type().String())
	}
	// (text messages have to be utf-8, or browsers close the connection)
	if !utf8.Valid(data) {
		return wsMessage{websocket.BinaryMessage, data}
	}
	return wsMessage{websocket.TextMessage, data}
}

// renderFragment renders v if it's a markup element. It's rendered in a
// session of its own: midnight keeps page state for renders inside dispatch,
// but publish also runs from ws callbacks and handlers sharing a page's kept
// state, where a plain render() still counts as a render of the mounted page
// and drops its components' state.
func renderFragment(l *lua.LState, v lua.LValue) (string, bool, error) {
	markup, isElement, err := pages.MarkupElement(l, v)
	if err != nil || !isElement {
		return "", false, err
	}
	if err := l.CallByParam(lua.P{Fn: l.GetField(markup, "session"), NRet: 1, Protect: true}); err != nil {
		return "", true, err
	}
	session := l.Get(-1)
	l.Pop(1)
	if err := l.CallByParam(lua.P{Fn: l.GetField(session, "render"), NRet: 1, Protect: true}, session, v); err != nil {
		return "", true, err
	}
	html := l.Get(-1).String()
	l.Pop(1)
	return html, true, nil
}

// setWS sets rest.ws, what any of the server's scripts can do w/ its
// websocket connections
func (s *Server) setWS(l *lua.LState, rest *lua.LTable) {
	l.SetField(rest, "ws", l.SetFuncs(l.NewTable(), map[string]lua.LGFunction{
		// publish(topic, message) returns how many connections it's sent to
		"publish": func(l *lua.LState) int {
			topic, msg := l.CheckString(1), wsOutgoing(l, 2)
			l.Push(lua.LNumber(s.ws.publish(topic, msg)))
			return 1
		},
	}))
}

// newWSValue makes the `ws` callbacks get, their connection
func newWSValue(l *lua.LState, c *wsConn) lua.LValue {
	ud := l.NewUserData()
	ud.Value = c
	mt := l.NewTable()
	l.SetField(mt, "__index", l.SetFuncs(l.NewTable(), map[string]lua.LGFunction{
		"send":        wsSend,
		"subscribe":   wsSubscribe,
		"unsubscribe": wsUnsubscribe,
		"close":       wsClose,
	}))
	l.SetMetatable(ud, mt)
	return ud
}

func checkWS(l *lua.LState) *wsConn {
	ud, _ := l.Get(1).(*lua.LUserData)
	if ud != nil {
		if c, ok := ud.Value.(*wsConn); ok {
			return c
		}
	}
	l.ArgError(1, "expected the connection (use ':' syntax, e.g. ws:send(...))")
	return nil
}

// ws:send(message) returns false if the connection is closed
func wsSend(l *lua.LState) int {
	l.Push(lua.LBool(checkWS(l).send(wsOutgoing(l, 2))))
	return 1
}

func wsSubscribe(l *lua.LState) int {
	c := checkWS(l)
	c.hub.subscribe(c, l.CheckString(2))
	return 0
}

func wsUnsubscribe(l *lua.LState) int {
	c := checkWS(l)
	c.hub.unsubscribe(c, l.CheckString(2))
	return 0
}

// ws:close([code [, reason]]), after what's already sent
func wsClose(l *lua.LState) int {
	c := checkWS(l)
	code, reason := l.OptInt(2, websocket.CloseNormalClosure), l.OptString(3, "")
	if code != websocket.CloseNormalClosure && (code < 3000 || code > 4999) {
		l.ArgError(2, "expected 1000, or a code of your own (3000 to 4999)")
	}
	if len(reason) > 123 {
		l.ArgError(3, "the reason can be at most 123 bytes")
	}
	c.close(code, reason)
	return 0
}
