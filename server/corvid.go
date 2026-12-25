package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/taybart/rest/corvid"
	"github.com/taybart/rest/pack"
)

// corvid = true serves the corvid js library: its modules in /corvid/, and all of
// it (w/o qr) at /corvid.js. Pages that handlers make get an import map, so
// scripts can import it by its package name.

// corvidRoutes adds its files. A packed server has the version it was packed
// with, otherwise it's the one in rest.
func (s *Server) corvidRoutes() error {
	files := corvid.Files
	if dir, ok := pack.Dir(path.Join(pack.LibDir, corvid.Dir)); ok {
		names, err := fs.Glob(dir, "*.js.gz")
		if err != nil {
			return err
		}
		files = map[string][]byte{}
		for _, name := range names {
			if files[strings.TrimSuffix(name, ".gz")], err = fs.ReadFile(dir, name); err != nil {
				return err
			}
		}
	}

	s.corvidMap = map[string]string{}
	add := func(url string, js, gz []byte) {
		s.corvidPaths = append(s.corvidPaths, url)
		s.Router.HandleFunc("GET "+url, s.loggedStatic(s.scriptHandler(js, gz)))
	}
	all := []byte("export * from './" + corvid.Dir + "/index.js'\n")
	add("/"+corvid.Dir+".js", all, nil)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		js, err := corvid.Unzip(files[name])
		if err != nil {
			return fmt.Errorf("%scorvid: %s: %w", s.logPrefix(), name, err)
		}
		url := "/" + corvid.Dir + "/" + name
		add(url, js, files[name])
		module := strings.TrimSuffix(name, ".js")
		switch {
		case module == "index":
			s.corvidMap[corvid.Package] = url
		case !strings.ContainsAny(module, "~-"): // (its build's runtime isn't for importing)
			s.corvidMap[corvid.Package+"/"+module] = url
		}
	}
	return nil
}

// CorvidPaths are the paths w/ corvid's files, if it's served
func (s *Server) CorvidPaths() []string { return s.corvidPaths }

// scriptHandler serves js, or gz to clients that accept it (nil for never)
func (s *Server) scriptHandler(js, gz []byte) http.HandlerFunc {
	sum := fmt.Sprintf("%x", sha256.Sum256(js))[:16]
	return func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		if s.Config.Response != nil {
			for k, v := range s.Config.Response.Headers {
				h.Set(k, v)
			}
		}
		h.Set("Content-Type", "text/javascript; charset=utf-8")
		h.Add("Vary", "Accept-Encoding")
		// (it changes when rest is updated: browsers check w/ the etag)
		if h.Get("Cache-Control") == "" {
			h.Set("Cache-Control", "no-cache")
		}
		body, etag := js, sum
		// (a range indexes into the uncompressed file)
		if gz != nil && r.Header.Get("Range") == "" && acceptsEncoding(r, "gzip") {
			body, etag = gz, sum+"-gz"
			h.Set("Content-Encoding", "gzip")
			h.Set("Content-Length", strconv.Itoa(len(gz)))
		}
		h.Set("ETag", `"`+etag+`"`)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
	}
}

var (
	importMapTag = regexp.MustCompile(`(?is)<!--.*?-->|<script\b[^>]*\btype\s*=\s*["']?importmap\b[^>]*>(.*?)</script\s*>`)
	// what an import map has to be before: anything that loads a module (any
	// script, to keep it simple), or the head's end
	importMapSpot = regexp.MustCompile(`(?is)<!--.*?-->|<script\b|<link\b[^>]*\bmodulepreload\b|</head\s*>`)
	headTag       = regexp.MustCompile(`(?i)<head[\s>]`)
)

// addImportMap adds corvid to the import map of an html page. Not all browsers
// can have more than one, so it's added to the page's if it has one. A page that
// maps corvid itself is left alone, and so is html that's not a whole page.
func (s *Server) addImportMap(res Response) Response {
	if len(s.corvidMap) == 0 || len(res.Body) == 0 {
		return res
	}
	if _, ok := headerKey(res.Headers, "Content-Encoding"); ok {
		return res
	}
	ctype := ""
	if k, ok := headerKey(res.Headers, "Content-Type"); ok {
		ctype = res.Headers[k]
	} else {
		ctype = http.DetectContentType(res.Body)
	}
	if !strings.HasPrefix(ctype, "text/html") || !headTag.Match(res.Body) {
		return res
	}
	body, ok := withImports(res.Body, s.corvidMap)
	if !ok {
		return res
	}
	res.Body = body
	if k, ok := headerKey(res.Headers, "Content-Length"); ok {
		delete(res.Headers, k) // (it's set when it's sent)
	}
	return res
}

func withImports(page []byte, add map[string]string) ([]byte, bool) {
	splice := func(from, to int, with []byte) []byte {
		return slices.Concat(page[:from], with, page[to:])
	}
	for _, m := range importMapTag.FindAllSubmatchIndex(page, -1) {
		if m[2] < 0 {
			continue // a comment
		}
		merged, ok := mergeImports(page[m[2]:m[3]], add)
		if !ok {
			return nil, false
		}
		return splice(m[2], m[3], merged), true
	}
	for _, m := range importMapSpot.FindAllIndex(page, -1) {
		if bytes.HasPrefix(page[m[0]:], []byte("<!--")) {
			continue
		}
		imports, err := json.Marshal(map[string]any{"imports": add})
		if err != nil {
			return nil, false
		}
		return splice(m[0], m[0], slices.Concat([]byte(`<script type="importmap">`), imports, []byte(`</script>`))), true
	}
	return nil, false
}

// mergeImports adds to an import map's imports. It's false if it isn't one, or
// it has corvid already.
func mergeImports(src []byte, add map[string]string) ([]byte, bool) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(src, &m); err != nil || m == nil {
		return nil, false
	}
	imports := map[string]json.RawMessage{}
	if raw, ok := m["imports"]; ok {
		if err := json.Unmarshal(raw, &imports); err != nil || imports == nil {
			return nil, false
		}
	}
	for name := range imports {
		if name == corvid.Package || strings.HasPrefix(name, corvid.Package+"/") {
			return nil, false
		}
	}
	for name, url := range add {
		imports[name], _ = json.Marshal(url)
	}
	var err error
	if m["imports"], err = json.Marshal(imports); err != nil {
		return nil, false
	}
	out, err := json.Marshal(m)
	return out, err == nil
}
