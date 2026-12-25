package server

import (
	"strings"
	"testing"
)

func TestAddImportMap(t *testing.T) {
	s := &Server{corvidMap: map[string]string{"@taybart/corvid": "/corvid/index.js"}}
	const ours = `<script type="importmap">{"imports":{"@taybart/corvid":"/corvid/index.js"}}</script>`
	for in, want := range map[string]string{
		`<html><head><title>x</title></head><body></body></html>`:                                        `<html><head><title>x</title>` + ours + `</head><body></body></html>`,
		`<head><meta charset="utf-8"><script type="module">1</script></head>`:                            `<head><meta charset="utf-8">` + ours + `<script type="module">1</script></head>`,
		`<head><link rel="stylesheet" href="a.css"><link rel="modulepreload" href="a.js"></head>`:        `<head><link rel="stylesheet" href="a.css">` + ours + `<link rel="modulepreload" href="a.js"></head>`,
		`<head><!-- <script type="importmap">{}</script> --></head>`:                                     `<head><!-- <script type="importmap">{}</script> -->` + ours + `</head>`,
		`<head><script type='importmap' nonce="n">{"imports":{"a":"/a.js"},"scopes":{}}</script></head>`: `<head><script type='importmap' nonce="n">{"imports":{"@taybart/corvid":"/corvid/index.js","a":"/a.js"},"scopes":{}}</script></head>`,
		`<head><script type=importmap>{}</script></head>`:                                                `<head><script type=importmap>{"imports":{"@taybart/corvid":"/corvid/index.js"}}</script></head>`,
		// left alone
		`<head><script type="importmap">{"imports":{"@taybart/corvid":"/mine.js"}}</script></head>`: "",
		`<head><script type="importmap">{"imports":{"@taybart/corvid/":"/mine/"}}</script></head>`:  "",
		`<head><script type="importmap">nope</script></head>`:                                       "",
		`<p>a part of a page</p><script>1</script>`:                                                 "",
		`<header>no head</header><script>1</script>`:                                                "",
	} {
		if want == "" {
			want = in
		}
		res := s.addImportMap(Response{Body: []byte(in), Headers: map[string]string{"content-type": "text/html; charset=utf-8", "Content-Length": "1"}})
		if string(res.Body) != want {
			t.Errorf("%s\n got %s\nwant %s", in, res.Body, want)
		}
		if _, ok := res.Headers["Content-Length"]; ok == (want != in) {
			t.Errorf("%s: headers %v", in, res.Headers)
		}
	}
	page := `<html><head></head></html>`
	if res := s.addImportMap(Response{Body: []byte(page)}); !strings.Contains(string(res.Body), ours) {
		t.Errorf("w/o a content type: %s", res.Body)
	}
	for k, v := range map[string]string{"Content-Type": "application/json", "Content-Encoding": "gzip"} {
		if res := s.addImportMap(Response{Body: []byte(page), Headers: map[string]string{k: v}}); string(res.Body) != page {
			t.Errorf("%s: %s: %s", k, v, res.Body)
		}
	}
	if res := (&Server{}).addImportMap(Response{Body: []byte(page)}); string(res.Body) != page {
		t.Errorf("w/o corvid: %s", res.Body)
	}
}
