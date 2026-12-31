package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/taybart/args"
	"github.com/taybart/log"
	"github.com/taybart/rest/pack"
)

func usage(u args.Usage) {
	cli := []string{
		"version", "no-color", "list", "flags",
	}
	server := []string{
		"addr", "serve", "dir", "spa", "listing", "file", "dev",
		"proxy", "cors", "response", "tls", "tailscale", "quiet", "new",
	}
	client := []string{
		"file", "block", "label",
		"test", "socket", "export", "out", "import", "side", "verbose",
	}

	var usage strings.Builder
	fmt.Fprintf(&usage, "%sRest %s\n%s", log.BoldBlue, u.Version, log.Reset)
	fmt.Fprintf(&usage, "%sCLI:\n%s", log.BoldGreen, log.Reset)
	u.BuildFlagString(&usage, cli)
	fmt.Fprintf(&usage, "%sServer:\n%s", log.BoldGreen, log.Reset)
	u.BuildFlagString(&usage, server)
	fmt.Fprintf(&usage, "%sClient:\n%s", log.BoldGreen, log.Reset)
	u.BuildFlagString(&usage, client)
	fmt.Println(usage.String())
}

var (
	a = args.App{
		Name:    "Rest",
		Version: "v0.14.0",
		Author:  "taybart",
		About:   "all the rest",
		Args: map[string]*args.Arg{
			/*** cli ***/
			"version": {
				Help:    "Print the version, and the commit it was built from",
				Default: false,
			},
			"no-color": {
				Short:   "nc",
				Help:    "No colors",
				Default: false,
			},
			"quiet": {
				Short:   "q",
				Help:    "Don't log server requests",
				Default: false,
			},
			"verbose": {
				Short:   "v",
				Help:    "More client logging",
				Default: false,
			},
			"list": {
				Help:    "List labels in file, or what's in a " + pack.Ext + " (files, handlers, env vars, what it needs)",
				Default: false,
			},
			"flags": {
				Help:    "Force built-in flags (overrides config.no_flags)",
				Default: false,
			},

			/*** server ***/
			"addr": {
				Short:   "a",
				Help:    "Address to listen on",
				Default: "localhost:8080",
			},
			"serve": {
				Short:   "s",
				Help:    "Run a server",
				Default: false,
			},
			"dir": {
				Short:   "d",
				Help:    "Directory to serve",
				Default: "",
			},
			"proxy": {
				Help: "Proxy requests to this target, host:port (http assumed) or a full url\n\tex: '-s --tailscale -a :13001 --proxy localhost:13000'",
			},
			"response": {
				Short: "r",
				Help:  `Response to send, json file path or inline in the format {"status": 200, "body": {"hello": "world"}}`,
			},
			"cors": {
				Help:    "Add cors headers",
				Default: false,
			},
			"tls": {
				Short:   "t",
				Help:    "TLS path name to be used for tls key/cert (defaults to no TLS)\n\tex: '-t ./keys/site.com' where the files ./keys/site.com.{key,crt} exist",
				Default: "",
			},
			"tailscale": {
				Help:    "Serve https using this machine's tailscale cert (needs the tailscale cli and HTTPS enabled on the tailnet)\n\tlistens on :8080 unless --addr is set so other tailnet devices can connect",
				Default: false,
			},
			"dev": {
				Help:    "Serve a file in dev mode: sets __REST_DEV=1, no handler cache, and pages reload when\n\tfiles change (under `run -w`) or rest restarts",
				Default: false,
			},
			"spa": {
				Help:    "Serve index.html in directory instead of 404",
				Default: false,
			},

			"listing": {
				Help:    "List the files of folders without an index.html (never dotfiles)",
				Default: false,
			},

			/*** client ***/
			"file": {
				Short: "f",
				Help:  "File to run, or a folder w/ one .rest file w/ a server block (ex. -s -f /var/www/site.com)",
			},
			"block": {
				Short:   "b",
				Help:    "Request block to run, 0-indexed",
				Default: -1,
			},
			"label": {
				Short: "l",
				Help:  "Request label to run",
			},
			"export": {
				Short: "e",
				Help:  "Export file to specified language (use ls to list)",
			},
			"out": {
				Help: "Output dir for -e static (default the server's export { out }, or dist), or file for -e " + pack.Name + " (default <file>" + pack.Ext + ")",
			},
			"new": {
				Help: "Make a new static site in this dir: pages in midnight, a dev server (make dev), and a static export (make build)",
			},
			"import": {
				Short: "i",
				Help:  "Scaffold a rest file from an OpenAPI spec (json), printed to stdout",
			},
			"side": {
				Help:    "What --import generates: client, server or both",
				Default: "both",
			},
			"ignore-fail": {
				Help:    "Ignore errors and run all blocks",
				Default: false,
			},
			"test": {
				Short:            "T",
				Help:             "Run the file's test blocks, or the one named (ex. -T checkout)",
				DoesNotNeedValue: true,
				Default:          "",
			},
			/*** socket ***/
			"socket": {
				Short:            "S",
				Help:             "Run the socket block (ignores requests)\n\tif set like \"--socket/-S run\", rest will run socket.run.order and exit",
				DoesNotNeedValue: true,
				Default:          "",
			},
		},
		UsageFunc: usage,
	}

	c = struct {
		// cli
		Version bool `arg:"version"`
		NoColor bool `arg:"no-color"`
		Quiet   bool `arg:"quiet"`
		Verbose bool `arg:"verbose"`
		Flags   bool `arg:"flags"`

		// server
		Addr      string `arg:"addr"`
		Serve     bool   `arg:"serve"`
		Dir       string `arg:"dir"`
		Response  string `arg:"response"`
		Proxy     string `arg:"proxy"`
		Cors      bool   `arg:"cors"`
		TLS       string `arg:"tls"`
		Tailscale bool   `arg:"tailscale"`
		SPA       bool   `arg:"spa"`
		Listing   bool   `arg:"listing"`
		Dev       bool   `arg:"dev"`

		// client
		File       string `arg:"file"`
		Block      int    `arg:"block"`
		Label      string `arg:"label"`
		List       bool   `arg:"list"`
		Socket     string `arg:"socket"`
		Test       string `arg:"test"`
		Export     string `arg:"export"`
		Out        string `arg:"out"`
		New        string `arg:"new"`
		Import     string `arg:"import"`
		Side       string `arg:"side"`
		IgnoreFail bool   `arg:"ignore-fail"`
	}{}
)

// serverFlags configure the ad-hoc server (-s w/o -f), a file's server block
// has its own settings for each
var serverFlags = map[string]string{
	"addr":      "address",
	"dir":       "directory",
	"cors":      "cors",
	"spa":       "spa",
	"listing":   "listing",
	"tls":       "tls",
	"tailscale": "tailscale",
	"quiet":     "quiet",
	"response":  "response",
	"proxy":     "proxy",
}

// checkServerFlags errors for server flags given w/ -f, which would be
// ignored (the server block is used as is)
func checkServerFlags() error {
	for _, flag := range slices.Sorted(maps.Keys(serverFlags)) {
		if a.UserSet(flag) {
			return fmt.Errorf("--%s doesn't apply to a file's server, set %s in its server block", flag, serverFlags[flag])
		}
	}
	return nil
}
