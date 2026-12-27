package request_test

import (
	"testing"

	"github.com/taybart/rest/request"
)

func TestBuildKeepsInlineQuery(t *testing.T) {
	cases := []struct {
		query map[string]string
		want  string
	}{
		{nil, "http://x/p?a=1&b=2"},
		{map[string]string{"c": "3"}, "http://x/p?a=1&b=2&c=3"},
		{map[string]string{"a": "override"}, "http://x/p?a=override&b=2"},
	}
	for _, c := range cases {
		r := request.Request{Method: "GET", URL: "http://x/p?a=1&b=2", Query: c.query}
		built, err := r.Build()
		if err != nil {
			t.Fatal(err)
		}
		if got := built.URL.String(); got != c.want {
			t.Errorf("query %v: got %s want %s", c.query, got, c.want)
		}
	}
}

func TestBuildBasicAuth(t *testing.T) {
	cases := []struct {
		auth, user, pass string
	}{
		{"user:pass", "user", "pass"},
		{"user:p:ss", "user", "p:ss"},
		{"user:", "user", ""},
	}
	for _, c := range cases {
		r := request.Request{Method: "GET", URL: "http://x/", BasicAuth: c.auth}
		built, err := r.Build()
		if err != nil {
			t.Errorf("%q: %v", c.auth, err)
			continue
		}
		if user, pass, _ := built.BasicAuth(); user != c.user || pass != c.pass {
			t.Errorf("%q: got user %q pass %q, want %q %q", c.auth, user, pass, c.user, c.pass)
		}
	}

	r := request.Request{Method: "GET", URL: "http://x/", BasicAuth: "user"}
	if _, err := r.Build(); err == nil {
		t.Error("expected an error without a colon")
	}
}
