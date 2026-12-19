package server_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/taybart/rest/server"
)

func wsHandler(path, script string, middleware ...string) *server.Handler {
	return &server.Handler{Method: "GET", Path: path, WS: true, WSFn: script, Lang: "midnight", Middleware: middleware}
}

func mnHandler(method, path, script string) *server.Handler {
	return &server.Handler{Method: method, Path: path, Fn: script, Lang: "midnight"}
}

func wsServer(t *testing.T, mws []*server.Middleware, handlers ...*server.Handler) *httptest.Server {
	t.Helper()
	ts := newServer(server.Config{Quiet: true, Middlewares: mws, Handlers: handlers})
	t.Cleanup(ts.Close)
	return ts
}

func wsDial(t *testing.T, ts *httptest.Server, path string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+path, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", path, err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	return conn
}

func wsExpect(t *testing.T, conn *websocket.Conn, want string) {
	t.Helper()
	_, got, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("expected %q, got error: %v", want, err)
	}
	if string(got) != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func wsWrite(t *testing.T, conn *websocket.Conn, msg string) {
	t.Helper()
	if err := conn.WriteMessage(websocket.TextMessage, []byte(msg)); err != nil {
		t.Fatal(err)
	}
}

func wsExpectClose(t *testing.T, conn *websocket.Conn, code int, reason string) {
	t.Helper()
	_, msg, err := conn.ReadMessage()
	closed := (*websocket.CloseError)(nil)
	if !errors.As(err, &closed) || closed.Code != code || closed.Text != reason {
		t.Fatalf("expected close %d %q, got %q, %v", code, reason, msg, err)
	}
}

func getBody(t *testing.T, url string) string {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

func TestWSMessages(t *testing.T) {
	ts := wsServer(t, nil, wsHandler("/ws/{name}", `
		local name, n = rest.req:path_value('name'), 0
		return {
			open = ws -> { ws:send("hi {name}") },
			message = (ws, msg) -> {
				n += 1
				if type(msg) == 'table' {
					ws:send({ n = n, text = msg.text })
				} else {
					ws:send("{n}: {msg}")
				}
			},
		}`))
	conn := wsDial(t, ts, "/ws/amy")
	wsExpect(t, conn, "hi amy")
	wsWrite(t, conn, "plain")
	wsExpect(t, conn, "1: plain")
	wsWrite(t, conn, `{"text": "json"}`)
	wsExpect(t, conn, `{"n":2,"text":"json"}`)
	wsWrite(t, conn, `{not json`)
	wsExpect(t, conn, "3: {not json")

	// its own state
	other := wsDial(t, ts, "/ws/bo")
	wsExpect(t, other, "hi bo")
	wsWrite(t, other, "x")
	wsExpect(t, other, "1: x")
}

func TestWSPublish(t *testing.T) {
	ts := wsServer(t, nil,
		wsHandler("/ws/{room}", `
			return { open = ws -> {
				ws:subscribe(rest.req:path_value('room'))
				ws:send('ready')
			} }`),
		mnHandler("GET", "/publish/{room}", `
			local room = rest.req:path_value('room')
			local n = rest.ws.publish(room, { to = room })
			rest.ws.publish(room, <p>{'<b>'}</p>)
			return { status = 200, body = "{n}" }`),
	)
	if got := getBody(t, ts.URL+"/publish/a"); got != "0" {
		t.Errorf("nobody's subscribed, sent to %s", got)
	}
	a1, a2, b := wsDial(t, ts, "/ws/a"), wsDial(t, ts, "/ws/a"), wsDial(t, ts, "/ws/b")
	for _, c := range []*websocket.Conn{a1, a2, b} {
		wsExpect(t, c, "ready")
	}
	if got := getBody(t, ts.URL+"/publish/a"); got != "2" {
		t.Errorf("expected 2 connections, sent to %s", got)
	}
	if got := getBody(t, ts.URL+"/publish/b"); got != "1" {
		t.Errorf("expected 1 connection, sent to %s", got)
	}
	for _, c := range []*websocket.Conn{a1, a2} {
		wsExpect(t, c, `{"to":"a"}`)
		wsExpect(t, c, "<p>&lt;b&gt;</p>")
	}
	wsExpect(t, b, `{"to":"b"}`) // (and nothing for a)

	// disconnecting unsubscribes
	a1.Close()
	deadline := time.Now().Add(5 * time.Second)
	for getBody(t, ts.URL+"/publish/a") != "1" {
		if time.Now().After(deadline) {
			t.Fatal("a closed connection is still subscribed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWSUnsubscribe(t *testing.T) {
	ts := wsServer(t, nil, wsHandler("/ws", `
		return {
			open = ws -> { ws:subscribe('a') },
			message = (ws, msg) -> {
				if msg == 'leave' { ws:unsubscribe('a') }
				ws:send("{rest.ws.publish('a', 'published')}")
			},
		}`))
	conn := wsDial(t, ts, "/ws")
	wsWrite(t, conn, "x")
	wsExpect(t, conn, "published")
	wsExpect(t, conn, "1")
	wsWrite(t, conn, "leave")
	wsExpect(t, conn, "0")
}

func TestWSClose(t *testing.T) {
	ts := wsServer(t, nil,
		wsHandler("/watch", `return { open = ws -> { ws:subscribe('closed'); ws:send('ready') } }`),
		wsHandler("/ws", `
			return {
				message = (ws, msg) -> {
					ws:send('bye')
					ws:close(4000, 'done')
					ws:send('too late')
				},
				close = (ws, code, reason) -> {
					ws:subscribe('closed')
					rest.ws.publish('closed', { code = code, reason = reason, sent = ws:send('x') })
				},
			}`),
		wsHandler("/error", `return { message = () -> { error('secret') } }`),
	)
	watch := wsDial(t, ts, "/watch")
	wsExpect(t, watch, "ready")

	conn := wsDial(t, ts, "/ws")
	wsWrite(t, conn, "x")
	wsExpect(t, conn, "bye")
	wsExpectClose(t, conn, 4000, "done")
	wsExpect(t, watch, `{"code":4000,"reason":"done","sent":false}`)

	// the client closing
	conn = wsDial(t, ts, "/ws")
	conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "leaving"))
	wsExpect(t, watch, `{"code":4001,"reason":"leaving","sent":false}`)

	conn = wsDial(t, ts, "/error")
	wsWrite(t, conn, "x")
	wsExpectClose(t, conn, websocket.CloseInternalServerErr, "")
}

func TestWSRefused(t *testing.T) {
	mws := []*server.Middleware{{Name: "auth", Lang: "midnight", Fn: `
		if rest.req:query('token') != 'ok' { return { status = 401 } }
		rest.ctx.user = 'amy'`}}
	echo := &server.Handler{Method: "GET", Path: "/echo", WS: true, Middleware: []string{"auth"}}
	expects := wsHandler("/expect", `return { open = ws -> { ws:send('ok') } }`)
	expects.Expect = &server.Expect{Query: map[string]string{"room": "a"}}
	ts := wsServer(t, mws, echo, expects,
		wsHandler("/auth", `return { open = ws -> { ws:send(rest.ctx.user) } }`, "auth"),
		wsHandler("/full", `return { status = 503, body = 'full' }`),
		wsHandler("/typo", `return { on_message = () -> {} }`),
		wsHandler("/nothing", `local x = 1`),
	)
	for path, status := range map[string]int{
		"/echo": 401, "/auth": 401, "/expect": 400, "/full": 503, "/typo": 500, "/nothing": 500,
	} {
		_, res, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+path, nil)
		if err == nil || res == nil || res.StatusCode != status {
			t.Errorf("%s: expected a %d, got %v (%v)", path, status, res, err)
		}
	}
	wsExpect(t, wsDial(t, ts, "/auth?token=ok"), "amy")
	wsExpect(t, wsDial(t, ts, "/expect?room=a"), "ok")
	conn := wsDial(t, ts, "/echo?token=ok")
	wsWrite(t, conn, "echo")
	wsExpect(t, conn, "echo")
}

// a client that doesn't read is dropped, instead of holding up publish
func TestWSSlowClient(t *testing.T) {
	ts := wsServer(t, nil,
		wsHandler("/ws", `return { open = ws -> { ws:subscribe('a'); ws:send('ready') } }`),
		mnHandler("GET", "/flood", `
			local big, n = string.rep('x', 100000), 1
			for i = 1, 2000 {
				n = rest.ws.publish('a', big)
				if n == 0 { break }
			}
			return { status = 200, body = "{n}" }`),
	)
	conn := wsDial(t, ts, "/ws")
	wsExpect(t, conn, "ready")
	if got := getBody(t, ts.URL+"/flood"); got != "0" {
		t.Errorf("the slow client wasn't dropped (sent to %s)", got)
	}
}

// publishing markup from a page's action keeps the page's component state
func TestWSPublishFromPage(t *testing.T) {
	ts := wsServer(t, nil,
		wsHandler("/ws", `return { open = ws -> { ws:subscribe('count'); ws:send('ready') } }`),
		&server.Handler{Method: "GET", Path: "/page", Lang: "midnight", Page: `
			local { state } = require('midnight.markup')
			local Counter = () -> {
				local s = state({ n = 0 })
				return <button onclick={() -> {
					s.n += 1
					rest.ws.publish('count', <b>{s.n}</b>)
				}}>{s.n}</button>
			}
			return <html><body><Counter/></body></html>`},
	)
	conn := wsDial(t, ts, "/ws")
	wsExpect(t, conn, "ready")
	page := getBody(t, ts.URL+"/page")
	id := regexp.MustCompile(`midnight\.rpc\((?:&quot;|&#39;|')([^'&]+)`).FindStringSubmatch(page)
	state := regexp.MustCompile(`X-Midnight-State['"]\]?: ['"]([^'"]+)`).FindStringSubmatch(page)
	if id == nil || state == nil {
		t.Fatalf("no action or state in the page: %v %v\n%s", id, state, page[max(0, len(page)-400):])
	}
	for _, want := range []string{"1", "2", "3"} {
		req, _ := http.NewRequest("POST", ts.URL+"/page", strings.NewReader(`{"id": "`+id[1]+`", "data": {}}`))
		req.Header.Set(server.StateHeader, state[1])
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if !strings.Contains(string(body), ">"+want+"</button>") {
			t.Errorf("expected the count to be %s: %s", want, body)
		}
		wsExpect(t, conn, "<b>"+want+"</b>")
	}
}
