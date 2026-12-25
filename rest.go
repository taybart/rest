// Package rest is a simple REST client
package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/taybart/rest/client"
	"github.com/taybart/rest/exports"
	"github.com/taybart/rest/exports/templates"
	"github.com/taybart/rest/file"
	restlua "github.com/taybart/rest/lua"
	"github.com/taybart/rest/pack"
	"github.com/taybart/rest/request"
	"github.com/taybart/rest/server"
)

type Rest struct {
	Parser   *file.Parser
	Requests map[string]*file.HCLRequest
	// Dev serves in dev mode (see server/dev.go)
	Dev      bool
	filename string
	// packed is true for a file from a packed server
	packed bool
}

// NewFile parses filename, or for a directory the one .rest file directly in
// it with a server block (see file.Resolve). A packed server's files are used by the
// whole process from then on (see pack.Use), so only one can be open. Its env vars are
// set here too, which can need a key (see pack/env.go).
func NewFile(filename string) (*Rest, error) {
	filename, err := file.Resolve(filename)
	if err != nil {
		return nil, err
	}
	packed := filename != "-" && pack.Is(filename)
	if packed {
		n, err := pack.Open(filename)
		if err != nil {
			return nil, err
		}
		if err := n.UseEnv(); err != nil {
			return nil, fmt.Errorf("%s: %w", filename, err)
		}
		pack.Use(n)
		filename = n.Entry
	}
	parser, err := file.NewParser(filename)
	if err != nil {
		return nil, err
	}
	rest := newRest(filename, parser)
	rest.packed = packed
	return rest, nil
}

// NewSource builds a Rest from in-memory source instead of a file on disk,
// hcl diagnostics are written to diagOut
func NewSource(name string, src []byte, diagOut io.Writer) (*Rest, error) {
	parser, err := file.NewParserFromSource(name, src, diagOut)
	if err != nil {
		return nil, err
	}
	return newRest(name, parser), nil
}

func newRest(filename string, parser *file.Parser) *Rest {
	rest := &Rest{
		filename: filename,
		Parser:   parser,
		Requests: make(map[string]*file.HCLRequest),
	}
	for i, block := range parser.Root.Requests {
		rest.Requests[block.Label] = block
		rest.Requests[block.Label].BlockIndex = i
	}
	return rest
}

func (rest *Rest) RequestByIndex(i int) (request.Request, error) {
	var ret *file.HCLRequest
	for _, r := range rest.Requests {
		if r.BlockIndex == i {
			ret = r
			break
		}
	}
	if ret == nil {
		return request.Request{}, errors.New("request not found")
	}

	return rest.Parser.Request(ret)
}

func (rest *Rest) Request(label string) (request.Request, error) {
	req, ok := rest.Requests[label]
	if !ok {
		return request.Request{}, errors.New("request label not found")
	}
	return rest.Parser.Request(req)
}

// Requester runs the file's request blocks with c, for rest.request in lua (see
// restlua.Requester). Each request is evaluated with its own ctx, so it's
// safe to use concurrently. Unlike running a file, skipped requests (ex.
// imported ones) can be run.
func (rest *Rest) Requester(c *client.Client) restlua.Requester {
	return func(ctx context.Context, target any, exports map[string]any) (*restlua.RequestResult, error) {
		var hreq *file.HCLRequest
		switch t := target.(type) {
		case string:
			hreq = rest.Requests[t]
		case int:
			for _, r := range rest.Requests {
				if r.BlockIndex == t {
					hreq = r
				}
			}
		}
		if hreq == nil {
			return nil, errors.New("request not found")
		}
		req, err := rest.Parser.WithExports(exports).Request(hreq)
		if err != nil {
			return nil, err
		}
		return c.RunContext(ctx, req)
	}
}

func (rest *Rest) RunFile(ignoreFail bool) error {
	return rest.RunFileTo(os.Stdout, ignoreFail)
}

// RunFileTo runs every request in the file, writing results and after hook
// output to w
func (rest *Rest) RunFileTo(w io.Writer, ignoreFail bool) error {

	// make sure to run blocks in order of appearance
	order := make([]string, 0, len(rest.Requests))
	for k := range rest.Requests {
		order = append(order, k)
	}

	// Sort keys by BlockIndex
	sort.Slice(order, func(i, j int) bool {
		return rest.Requests[order[i]].BlockIndex < rest.Requests[order[j]].BlockIndex
	})

	client, err := client.New(rest.Parser.Config)
	if err != nil {
		return err
	}
	client.Out = w
	for _, label := range order {
		req, err := rest.Request(label)
		if err != nil {
			return err
		}

		if req.Skip {
			// TODO: what to do for usability, should probably warn user
			// log.Warn("skipping", req.Label)
			continue
		}

		res, exports, err := client.Do(req)
		if err != nil {
			if !ignoreFail {
				return err
			}
			fmt.Fprintln(w, err)
		}
		rest.Parser.AddExportsCtx(exports)

		if res != "" {
			fmt.Fprintln(w, res)
		}
	}
	return nil
}

func (rest *Rest) RunLabel(label string) error {
	return rest.RunLabelTo(os.Stdout, label)
}

// RunLabelTo runs one request, writing its result and after hook output to w
func (rest *Rest) RunLabelTo(w io.Writer, label string) error {
	req, err := rest.Request(label)
	if err != nil {
		return err
	}
	return rest.run(w, req)
}

func (rest *Rest) RunIndex(block int) error {
	req, err := rest.RequestByIndex(block)
	if err != nil {
		return err
	}
	return rest.run(os.Stdout, req)
}

func (rest *Rest) run(w io.Writer, req request.Request) error {
	client, err := client.New(rest.Parser.Config)
	if err != nil {
		return err
	}
	client.Out = w

	if req.Skip {
		return errors.New("request marked as skip = true")
	}

	res, _, err := client.Do(req)
	if res != "" {
		fmt.Fprintln(w, res)
	}
	return err
}

func (rest *Rest) RunSocket(socketArg string) error {
	socket, err := rest.Parser.Socket()
	if err != nil {
		return err
	}
	if len(socket.Playbook) == 0 {
		return fmt.Errorf("no socket in file")
	}
	client, err := client.New(rest.Parser.Config)
	if err != nil {
		return err
	}
	if err := client.DoSocket(socketArg, socket); err != nil {
		return err
	}
	return nil
}

func (rest *Rest) RunServer() error {
	s, err := rest.Server()
	if err != nil {
		return err
	}
	if s.Config.Addr == "" {
		return errors.New("missing required server block")
	}
	return s.Serve()
}

// Server makes the file's server, which can run its request blocks
// (rest.request in lua).
func (rest *Rest) Server() (*server.Server, error) {
	config, err := rest.serverConfig()
	if err != nil {
		return nil, err
	}
	return server.New(config), nil
}

// serverConfig is the file's server block, w/ its requester (and dev mode)
func (rest *Rest) serverConfig() (server.Config, error) {
	if rest.Dev && rest.packed {
		return server.Config{}, errors.New("--dev is for working on a site, a packed server's files don't change")
	}
	config, err := rest.Parser.Server()
	if err != nil {
		return config, err
	}
	// the server's requests don't share cookies (between its users)
	cfg := rest.Parser.Config
	cfg.NoCookies = true
	c, err := client.New(cfg)
	if err != nil {
		return config, err
	}
	config.Requester = rest.Requester(c)
	if rest.Dev {
		config.Dev = true
		// (after Server(), which evaluated the block's read()s)
		config.DevSources = rest.Parser.Sources()
		// (an export doesn't reload pages)
		config.DevIgnore = []string{config.ExportOut()}
	}
	return config, nil
}

// ExportStatic writes the server block's pages and directory as a static
// site (see exports/static.go), to out (default the block's export out, or
// dist), logging what it wrote to w
func (rest *Rest) ExportStatic(w io.Writer, out string) error {
	if rest.filename == "-" {
		return errors.New("static: needs a file, not stdin")
	}
	if rest.Dev {
		return errors.New("static: can't export in dev mode")
	}
	config, err := rest.serverConfig()
	if err != nil {
		return err
	}
	if config.Addr == "" {
		return errors.New("static: missing required server block")
	}
	// (the export prints its own lines)
	config.Quiet = true
	return exports.ToStatic(server.New(config), exports.StaticOptions{
		Out:     out,
		FileDir: filepath.Dir(rest.filename),
		Log:     w,
	})
}

func (rest *Rest) Export(export, label string, block int) error {
	return rest.ExportTo(os.Stdout, export, label, block)
}

// ExportSystemd writes the rest@.service template unit (see
// exports.ToSystemd, which doesn't need a file), after checking the file has
// a server block. Its install comment uses the server's name, or the file's
// folder name.
func (rest *Rest) ExportSystemd(w io.Writer) error {
	if rest.filename == "-" {
		return errors.New("systemd: needs a file, not stdin")
	}
	cfg, err := rest.Parser.Server()
	if err != nil {
		return err
	}
	if cfg.Addr == "" {
		return errors.New("systemd: missing required server block")
	}
	site := cfg.Name
	if site == "" {
		site = exports.SiteName(rest.filename)
	}
	return exports.ToSystemd(w, site)
}

// ExportTo renders requests as snippets using a built-in template (curl, go,
// js), a template file path, or postman. With no label or block (-1) every
// request is exported in file order.
func (rest *Rest) ExportTo(w io.Writer, export, label string, block int) error {
	if export == "?" || export == "ls" || export == "list" {
		for _, e := range templates.Builtins() {
			fmt.Fprintln(w, e)
		}
		fmt.Fprintln(w, "postman")
		fmt.Fprintln(w, "openapi")
		fmt.Fprintln(w, "systemd")
		fmt.Fprintln(w, "static")
		fmt.Fprintln(w, pack.Name)
		fmt.Fprintln(w, "key")
		return nil
	}
	if export == pack.Name {
		if rest.packed {
			return errors.New(pack.Name + ": it's already packed")
		}
		return exports.ToPack(rest.filename, exports.PackOptions{Log: w})
	}
	if export == "static" {
		return rest.ExportStatic(w, "")
	}
	if export == "systemd" {
		return rest.ExportSystemd(w)
	}
	// openapi describes the server block, not requests
	if export == "openapi" {
		cfg, err := rest.Parser.Server()
		if err != nil {
			return err
		}
		return exports.ToOpenAPI(w, rest.filename, cfg, rest.Parser.SchemaValues())
	}
	// resolve the template before evaluating requests so a bad -e fails fast
	var t *templates.Template
	if export != "postman" {
		var err error
		if t, err = templates.Get(export); err != nil {
			return err
		}
	}

	treqs := []templates.Request{}
	for _, hreq := range rest.orderedRequests() {
		if label != "" && label != hreq.Label {
			continue
		}
		if block >= 0 && block != hreq.BlockIndex {
			continue
		}
		req, err := rest.Parser.Request(hreq)
		if err != nil {
			return err
		}
		// same as running: skipped requests drop out of the whole file and
		// asking for one directly is an error
		if req.Skip {
			if label != "" || block >= 0 {
				return fmt.Errorf("%s: request marked as skip = true", req.Label)
			}
			continue
		}
		treq, err := toTemplateRequest(req, rest.Parser.Config.UserAgent)
		if err != nil {
			return fmt.Errorf("%s: %w", req.Label, err)
		}
		treqs = append(treqs, treq)
	}
	if len(treqs) == 0 {
		if label != "" {
			return fmt.Errorf("request label %q not found", label)
		}
		if block >= 0 {
			return fmt.Errorf("request block %d not found", block)
		}
		return errors.New("no requests to export (all marked skip = true?)")
	}
	if export == "postman" {
		return exports.ToPostman(w, rest.filename, treqs, rest.Parser.SchemaValues())
	}
	return t.Execute(w, treqs)
}

func (rest *Rest) orderedRequests() []*file.HCLRequest {
	reqs := make([]*file.HCLRequest, 0, len(rest.Requests))
	for _, r := range rest.Requests {
		reqs = append(reqs, r)
	}
	sort.Slice(reqs, func(i, j int) bool { return reqs[i].BlockIndex < reqs[j].BlockIndex })
	return reqs
}

// toTemplateRequest splits a parsed request into the parts templates get,
// templates.Request.URL/Headers recombine them into what rest would send
func toTemplateRequest(req request.Request, userAgent string) (templates.Request, error) {
	u, err := url.Parse(req.URL)
	if err != nil {
		return templates.Request{}, err
	}
	// same merge as request.Build: inline params, query block wins
	query := u.Query()
	for k, v := range req.Query {
		query.Set(k, v)
	}
	u.RawQuery = ""
	u.ForceQuery = false

	auth := templates.Auth{}
	if req.BasicAuth != "" {
		user, pass, ok := strings.Cut(req.BasicAuth, ":")
		if !ok {
			return templates.Request{}, errors.New("malformed basic auth value should be -> user:password")
		}
		auth = templates.Auth{Type: "basic", User: user, Password: pass}
	}
	// rest sends two Authorization headers if both are set, snippets just use bearer
	if req.BearerToken != "" {
		auth = templates.Auth{Type: "bearer", Token: req.BearerToken}
	}
	if userAgent == request.DefaultConfig().UserAgent {
		userAgent = ""
	}

	body := req.Body
	if body == "null" {
		body = ""
	}
	if body != "" && strings.HasPrefix(strings.ToLower(req.Headers["Content-Type"]), "application/json") {
		var buf bytes.Buffer
		if json.Compact(&buf, []byte(body)) == nil {
			body = buf.String()
		}
	}

	expect := templates.Expect{Status: req.ExpectStatus}
	if req.Expect != nil {
		expect.Headers = req.Expect.Headers
		expect.Body = req.Expect.Body
		expect.Additional = req.Expect.Additional
		if req.Expect.Status != 0 {
			expect.Status = req.Expect.Status
		}
	}

	method := strings.ToUpper(req.Method)
	if method == "" {
		method = "GET"
	}
	headers := map[string]string{}
	maps.Copy(headers, req.Headers)
	return templates.Request{
		Label:          req.Label,
		Method:         method,
		BaseURL:        u.String(),
		Query:          query,
		RequestHeaders: headers,
		Auth:           auth,
		UserAgent:      userAgent,
		Cookies:        req.Cookies,
		Body:           body,
		Expect:         expect,
	}, nil
}
