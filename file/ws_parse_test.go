package file_test

import (
	"strings"
	"testing"
)

func TestParseWS(t *testing.T) {
	config, err := parseServer(t, `
server {
  address = ":0"
  handler "GET" "/echo" {
    ws = true
  }
  handler "GET" "/off" {
    ws = false
    response {
      status = 200
    }
  }
  handler "GET" "/ws" {
    ws = <<-MN
      return { open = ws -> { ws:send('hi') } }
    MN
  }
}
`)
	if err != nil {
		t.Fatal(err)
	}
	echo, off, ws := config.Handlers[0], config.Handlers[1], config.Handlers[2]
	if !echo.WS || echo.WSFn != "" {
		t.Errorf("ws = true should echo: %+v", echo)
	}
	if off.WS {
		t.Error("ws = false is a websocket handler")
	}
	if !ws.WS || !strings.Contains(ws.WSFn, "ws:send") || ws.Lang != "midnight" {
		t.Errorf("expected a midnight ws script: %+v", ws)
	}
}

func TestParseWSErrors(t *testing.T) {
	for attrs, want := range map[string]string{
		`"GET" "/x" {
			ws = 1
		}`: "must be true (echo) or a script",
		`"GET" "/x" {
			ws = " "
		}`: "empty script",
		`"POST" "/x" {
			ws = "return {}"
		}`: "only works for GET",
		`"GET" "/x" {
			ws = "return {}"
			fn = "return {}"
		}`: "can't be used with",
		`"GET" "/x" {
			ws    = "return {}"
			proxy = "localhost:1"
		}`: "can't be used with",
		`"GET" "/x" {
			ws       = "return {}"
			stateful = true
		}`: "doesn't need stateful",
	} {
		_, err := parseServer(t, "server {\n address = \":0\"\n handler "+attrs+"\n}\n")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: expected an error with %q, got %v", attrs, want, err)
		}
	}
}
