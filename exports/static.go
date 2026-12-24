package exports

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/taybart/rest/corvid"
	"github.com/taybart/rest/pack"
	"github.com/taybart/rest/server"
)

// Static export (rest -e static): a server block's pages, written out as a
// static site. Each GET handler w/o path params (and each path in a
// handler's `export = [...]`) is requested in-process, through the server's
// own router (so middleware, fn / page / response / proxy, and patterns work
// exactly like when it's served), and its body is written to a file. The
// server's `directory` is copied in first, so the pages go over it.
//
//	/, /x/, /{$}, /x/{$}  -> index.html in that dir
//	/x.html (any ext)     -> that file
//	/x                    -> x/index.html (so /x works on any static host)
//
// 2xx responses are written. A non-2xx is too for a path w/ an extension (ex.
// /404.html, a static host's error page). Anything else (3xx, a 500, a 401
// from middleware) fails the export, as does an interactive page or a
// stateful handler (one that keeps a lua state, which a static file can't
// run).

// StaticOptions configure ToStatic.
type StaticOptions struct {
	// Out is the output dir (default the server's export out, ex. dist)
	Out string
	// FileDir is the rest file's dir, which Out can't be (or contain)
	FileDir string
	// Log gets a line per page and a summary (nil for none)
	Log io.Writer
}

// StaticPage is a page the export writes.
type StaticPage struct {
	Path string // the request path
	File string // the file it's written to, relative to the output dir
}

type staticResult struct {
	StaticPage
	body []byte
}

// StaticPages lists the pages a server's handlers export, in handler order,
// and the handlers that are skipped (w/ path params but no export paths), as
// "METHOD /path" for a note.
func StaticPages(c server.Config) (pages []StaticPage, skipped []string, err error) {
	files := map[string]string{}
	add := func(h *server.Handler, path string) error {
		file := StaticFile(path)
		if other, ok := files[file]; ok {
			return fmt.Errorf("%s and %s both export to %s", other, path, file)
		}
		files[file] = path
		pages = append(pages, StaticPage{Path: path, File: file})
		return nil
	}
	for _, h := range c.Handlers {
		if !strings.EqualFold(h.Method, "GET") || h.WS || h.NoExport {
			continue
		}
		if len(h.ExportPaths) > 0 {
			for _, p := range h.ExportPaths {
				if err := add(h, p); err != nil {
					return nil, nil, err
				}
			}
			continue
		}
		if hasParams(h.Path) {
			skipped = append(skipped, h.Method+" "+h.Path)
			continue
		}
		if err := add(h, strings.TrimSuffix(h.Path, "{$}")); err != nil {
			return nil, nil, err
		}
	}
	return pages, skipped, nil
}

// hasParams is true for a path w/ wildcards ({name}, {name...}), but not the
// exact match marker {$}
func hasParams(path string) bool {
	return strings.Contains(strings.TrimSuffix(path, "{$}"), "{")
}

// StaticFile is the file a request path is exported to (relative, w/ /'s)
func StaticFile(path string) string {
	path = strings.TrimSuffix(path, "{$}")
	switch {
	case strings.HasSuffix(path, "/"):
		path += "index.html"
	case pathpkg.Ext(path) == "":
		path += "/index.html"
	}
	return strings.TrimPrefix(pathpkg.Clean("/"+path), "/")
}

// ToStatic exports the server's pages to opts.Out (see the top of this file).
// Every page is rendered before anything is written, so a failing page
// leaves the last export as it was.
func ToStatic(s *server.Server, opts StaticOptions) error {
	if err := s.SetupErr(); err != nil {
		return fmt.Errorf("static: %w", err)
	}
	out := opts.Out
	if out == "" {
		out = s.Config.ExportOut()
	}
	outAbs, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	var dirAbs string
	if s.Config.Dir != "" {
		if dirAbs, err = filepath.Abs(s.Config.Dir); err != nil {
			return err
		}
	}
	if err := checkOut(outAbs, dirAbs, opts.FileDir); err != nil {
		return fmt.Errorf("static: output dir %s %w", out, err)
	}

	pages, skipped, err := StaticPages(s.Config)
	if err != nil {
		return fmt.Errorf("static: %w", err)
	}
	if len(pages) == 0 {
		return errors.New("static: no pages to export (GET handlers w/o path params, or w/ export = [...])")
	}
	if s.Config.Corvid {
		pages = append(pages, StaticPage{Path: corvid.Path, File: StaticFile(corvid.Path)})
	}
	// w/o a base_url, requests are just a path (so rest.req.url is too, and
	// pages can leave out canonical links instead of linking to localhost)
	base := ""
	if s.Config.Export != nil && s.Config.Export.BaseURL != "" {
		base = strings.TrimSuffix(s.Config.Export.BaseURL, "/")
	}

	results := make([]staticResult, 0, len(pages))
	for _, page := range pages {
		body, err := renderStatic(s, base, page)
		if err != nil {
			return err
		}
		results = append(results, staticResult{page, body})
	}

	if err := os.RemoveAll(outAbs); err != nil {
		return err
	}
	if err := os.MkdirAll(outAbs, 0o755); err != nil {
		return err
	}
	copied := map[string]bool{}
	if dirAbs != "" {
		src, packed := pack.Dir(s.Config.Dir)
		if !packed {
			src = os.DirFS(dirAbs)
		}
		if err := copyDir(src, outAbs, copied); err != nil {
			return fmt.Errorf("static: copying %s: %w", s.Config.Dir, err)
		}
	}
	logf := func(format string, args ...any) {
		if opts.Log != nil {
			fmt.Fprintf(opts.Log, format, args...)
		}
	}
	for _, r := range results {
		dst := filepath.Join(outAbs, filepath.FromSlash(r.File))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, r.body, 0o644); err != nil {
			return err
		}
		note := ""
		if copied[r.File] {
			// (ex. a stale public/index.html next to a /{$} handler)
			note = fmt.Sprintf(" (over %s/%s)", s.Config.Dir, r.File)
		}
		logf("%s -> %s%s\n", r.Path, filepath.Join(out, filepath.FromSlash(r.File)), note)
	}
	for _, h := range skipped {
		logf("skipped %s: it has path params, list its pages w/ export = [\"/...\"]\n", h)
	}
	if dirAbs != "" {
		logf("copied %d files from %s\n", len(copied), s.Config.Dir)
	}
	return nil
}

// checkOut refuses output dirs that cleaning would lose files from: the rest
// file's dir (or one above it), the served directory, or one inside / above
// it
func checkOut(out, dir, fileDir string) error {
	if fileDir != "" {
		if abs, err := filepath.Abs(fileDir); err == nil && within(out, abs) {
			return errors.New("would replace the rest file's dir")
		}
	}
	if dir != "" && (within(out, dir) || within(dir, out)) {
		return errors.New("overlaps the server's directory (it's copied into the output)")
	}
	return nil
}

// within is true if abs is dir or under it
func within(dir, abs string) bool {
	rel, err := filepath.Rel(dir, abs)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// renderStatic requests a page through the server's router
func renderStatic(s *server.Server, base string, page StaticPage) ([]byte, error) {
	req := httptest.NewRequest(http.MethodGet, base+page.Path, nil)
	rec := httptest.NewRecorder()
	kept := s.KeptStates()
	s.Server.Handler.ServeHTTP(rec, req)
	res := rec.Result()
	fail := func(format string, args ...any) error {
		return fmt.Errorf("static: %s: %s", page.Path, fmt.Sprintf(format, args...))
	}
	if s.KeptStates() > kept {
		return nil, fail("is interactive (it keeps a lua state for its actions or later requests), a static file can't run those")
	}
	switch code := res.StatusCode; {
	case code >= 200 && code < 300:
	case code >= 400 && pathpkg.Ext(page.Path) != "":
		// an error page (ex. /404.html)
	case code >= 300 && code < 400:
		return nil, fail("redirects (%d to %s), which a static export can't do", code, res.Header.Get("Location"))
	default:
		body := strings.TrimSpace(rec.Body.String())
		if len(body) > 200 {
			body = body[:200] + "..."
		}
		return nil, fail("%d %s", code, body)
	}
	return rec.Body.Bytes(), nil
}

// copyDir copies src's files into dst (w/o .DS_Store, or files and dirs
// starting w/ _, which are dev only by convention), recording each
// copied file (relative, w/ /'s) in copied
func copyDir(src fs.FS, dst string, copied map[string]bool) error {
	var files []string
	err := fs.WalkDir(src, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		name := d.Name()
		if name == ".DS_Store" || strings.HasPrefix(name, "_") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, path := range files {
		to := filepath.Join(dst, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := copyFile(src, path, to); err != nil {
			return err
		}
		copied[path] = true
	}
	return nil
}

func copyFile(src fs.FS, path, dst string) error {
	in, err := src.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
