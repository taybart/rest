package server

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"time"

	"github.com/taybart/rest/corvid"
	"github.com/taybart/rest/pack"
)

// corvidHandler serves corvid (corvid = true). A packed server has the version
// it was packed with, otherwise it's the one in rest.
func (s *Server) corvidHandler() (http.HandlerFunc, error) {
	gz := corvid.Gzipped
	if lib, ok := pack.Dir(pack.LibDir); ok {
		if packed, err := fs.ReadFile(lib, corvid.File); err == nil {
			gz = packed
		}
	}
	js, err := corvid.Unzip(gz)
	if err != nil {
		return nil, fmt.Errorf("%scorvid: %w", s.logPrefix(), err)
	}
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
		if r.Header.Get("Range") == "" && acceptsEncoding(r, "gzip") {
			body, etag = gz, sum+"-gz"
			h.Set("Content-Encoding", "gzip")
			h.Set("Content-Length", strconv.Itoa(len(gz)))
		}
		h.Set("ETag", `"`+etag+`"`)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
	}, nil
}
