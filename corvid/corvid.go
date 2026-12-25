// Package corvid has the corvid library (https://github.com/taybart/corvid),
// for servers w/ corvid = true. `make corvid` updates it.
package corvid

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"strings"
)

const (
	// Package is its npm name, which pages import it by
	Package = "@taybart/corvid"
	// Dir is the folder servers have its modules in, and packed servers (in their
	// pack.LibDir)
	Dir = "corvid"
)

//go:embed js/*.js.gz
var embedded embed.FS

// Files are its modules, gzipped, by name (ex. "dom.js"). They import each
// other, and not a bundle, so that there's one copy of each: qr checks if it's
// given an instance of dom's el.
var Files = load()

func load() map[string][]byte {
	entries, err := embedded.ReadDir("js")
	if err != nil {
		panic(err)
	}
	files := make(map[string][]byte, len(entries))
	for _, e := range entries {
		gz, err := embedded.ReadFile("js/" + e.Name())
		if err != nil {
			panic(err)
		}
		files[strings.TrimSuffix(e.Name(), ".gz")] = gz
	}
	return files
}

// Unzip is the js of a gzipped module
func Unzip(gz []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}
