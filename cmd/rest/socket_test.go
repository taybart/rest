package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// a websocket server that says who connected (its Authorization and X-Who
// headers), then echoes messages, and closes w/ 4000 on "bye"
func socketTestServer(t *testing.T) *httptest.Server {
	upgrader := websocket.Upgrader{}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			fmt.Fprint(w, `{"token":"abc"}`)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		hello := fmt.Sprintf("hi %s%s", r.Header.Get("Authorization"), r.Header.Get("X-Who"))
		conn.WriteMessage(websocket.TextMessage, []byte(hello))
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if string(msg) == "bye" {
				conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4000, "done"))
				time.Sleep(100 * time.Millisecond)
				return
			}
			conn.WriteMessage(websocket.TextMessage, msg)
		}
	}))
}

func TestRunCLISocket(t *testing.T) {
	restoreArgs(t)
	origArgs := os.Args
	defer func() { os.Args = origArgs }()

	ts := socketTestServer(t)
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http")

	tmpDir := t.TempDir()
	outFile := filepath.Join(tmpDir, "out.txt")
	scriptFile := filepath.Join(tmpDir, "socket.rest")
	content := `request "login" {
  url = "` + ts.URL + `/login"
  after = <<MN
    rest.ctx.token = json.decode(rest.res.body).token
  MN
}

socket {
  url = "` + wsURL + `/ws"
  headers = ["Authorization: Bearer ${ctx.token}"]
  run = {
    delay = "10ms"
    order = ["ping", "noop", "raw"]
  }
  playbook = {
    ping = { msg = "ping" }
    raw = raw("RAW")
  }
}

cli {
  fn = <<MN
    local out = {}
    local function recv(ws) {
      local msg, err = ws:recv(2)
      table.insert(out, msg || "err:" .. err)
    }

    rest.label("login")
    local ws = rest.socket()
    recv(ws)                 -- hello, w/ the token from the login
    ws:send("plain")
    recv(ws)
    ws:send({ a = 1 })
    recv(ws)
    ws:run("ping")
    recv(ws)
    ws:run()
    recv(ws)
    recv(ws)
    local ok, err = ws:run("nope")
    table.insert(out, err)
    local msg, err = ws:recv(0.05)
    table.insert(out, err)
    ws:send("bye")
    recv(ws)
    ok, err = ws:send("after")
    table.insert(out, err)

    local other = rest.socket({ url = "` + wsURL + `/other", headers = { ["X-Who"] = "me" } })
    recv(other)
    other:close()
    other:close()

    local none, err = rest.socket("ws://127.0.0.1:1")
    table.insert(out, none == nil && "dial failed" || "dial ok")

    local f = io.open("` + outFile + `", "w")
    f:write(table.concat(out, "\n"))
    f:close()
  MN
}
`
	if err := os.WriteFile(scriptFile, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	os.Args = []string{"rest", "-f", scriptFile}
	if err := run(); err != nil {
		t.Fatalf("run() failed: %v", err)
	}

	got, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"hi Bearer abc",
		"plain",
		`{"a":1}`,
		`{"msg":"ping"}`,
		`{"msg":"ping"}`,
		"RAW",
		"no such playbook entry: nope",
		"timeout",
		"err:closed: 4000 done",
		"closed: 4000 done",
		"hi me",
		"dial failed",
	}, "\n")
	if string(got) != want {
		t.Fatalf("got\n%s\n\nwant\n%s", got, want)
	}
}
