package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/taybart/rest/server"
)

// serveFile runs the file's server block (-s -f)
func serveFile(t target) error {
	if err := checkServerFlags(); err != nil {
		return err
	}
	if c.Dev && !t.packed { // (RunServer refuses a packed one)
		// set before parsing, so env("__REST_DEV") sees it
		os.Setenv("__REST_DEV", "1")
		t.file = nil
	}
	f, err := t.load()
	if err != nil {
		return err
	}
	f.Dev = c.Dev
	return f.RunServer()
}

// serveFlags runs a server that's all flags (-s w/o -f)
func serveFlags() error {
	if c.Dev {
		return errors.New("--dev serves a file, use it w/ -f")
	}
	// FIXME: idk if this works the same as before
	res, err := parseServerResponse(c.Response)
	if err != nil {
		return err
	}
	var proxy *server.Proxy
	if c.Proxy != "" {
		if c.Dir != "" || c.Response != "" {
			return errors.New("--proxy can't be used w/ --dir or --response")
		}
		proxy = &server.Proxy{Target: c.Proxy}
	}
	addr := c.Addr
	if c.Tailscale && !a.UserSet("addr") {
		// the default is localhost, which tailnet peers can't reach
		addr = ":8080"
	}
	s := server.New(server.Config{
		Addr:      addr,
		Dir:       c.Dir,
		Quiet:     c.Quiet,
		Cors:      c.Cors,
		Response:  res,
		Proxy:     proxy,
		SPA:       c.SPA,
		Listing:   c.Listing,
		TLS:       c.TLS,
		Tailscale: c.Tailscale,
	})
	return s.Serve()
}

func parseServerResponse(responseFlag string) (*server.Response, error) {
	if responseFlag == "" {
		return nil, nil
	}
	// check if c.Res is a file or inline
	if _, err := os.Stat(responseFlag); err == nil {
		f, err := os.ReadFile(responseFlag)
		if err != nil {
			return nil, err
		}
		res := &server.Response{}
		if err := json.Unmarshal(f, res); err != nil {
			return nil, err
		}
		return res, nil
	}
	res := &server.Response{}
	if err := json.Unmarshal([]byte(responseFlag), res); err != nil {
		return nil, fmt.Errorf(
			"could not unmarshal inline response: %s %w",
			[]byte(c.Response), err)
	}
	return res, nil
}
