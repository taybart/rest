// Package corvid has the corvid library (https://github.com/taybart/corvid),
// for servers w/ corvid = true. `make corvid` updates it.
package corvid

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
)

const (
	// Path is where servers have it
	Path = "/corvid.js"
	// File is its name in a packed server's pack.LibDir
	File = "corvid.js.gz"
)

// Gzipped is the minified bundle (everything but qr)
//
//go:embed corvid.js.gz
var Gzipped []byte

// Unzip is the js in a gzipped bundle
func Unzip(gz []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}
