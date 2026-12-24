package file_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/taybart/rest"
	"github.com/taybart/rest/request"
)

func TestBasicParse(t *testing.T) {
	rest := parse(t, "../doc/examples/client/basic.rest", 1)

	basic := request.Request{
		Label:   "basic",
		URL:     "http://localhost:18080/__echo__",
		Method:  "POST",
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    `{"data":"hello world"}`,
	}

	built, err := rest.Request("basic")
	if err != nil {
		t.Fatal(err)
	}
	if !built.Equal(basic) {
		t.Fatalf("expected request to match:\n%s\n%s\n", basic, built)
	}

}

func TestFormHeaderBodyParse(t *testing.T) {
	tmpDir := t.TempDir()
	filename := filepath.Join(tmpDir, "form.rest")
	content := `request "form_auto" {
  url = "http://localhost:18080/login"
  method = "POST"
  headers = {
    "Content-Type" = "application/x-www-form-urlencoded"
  }
  body = {
    username = "alice"
    count    = 2
    tags     = ["a", "b"]
  }
}

request "json_default" {
  url = "http://localhost:18080/login"
  method = "POST"
  body = {
    username = "alice"
  }
}
`
	if err := os.WriteFile(filename, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	r, err := rest.NewFile(filename)
	if err != nil {
		t.Fatal(err)
	}

	formReq, err := r.Request("form_auto")
	if err != nil {
		t.Fatal(err)
	}
	if formReq.Body != "count=2&tags=a&tags=b&username=alice" {
		t.Fatalf("unexpected form body: %s", formReq.Body)
	}

	jsonReq, err := r.Request("json_default")
	if err != nil {
		t.Fatal(err)
	}
	if jsonReq.Body != `{"username":"alice"}` {
		t.Fatalf("unexpected json body: %s", jsonReq.Body)
	}
	if jsonReq.Headers["Content-Type"] != "application/json" {
		t.Fatalf("expected default Content-Type application/json, got: %q", jsonReq.Headers["Content-Type"])
	}
}

func TestDefaultContentTypeConfig(t *testing.T) {
	tmpDir := t.TempDir()
	filename := filepath.Join(tmpDir, "no_default_ct.rest")
	content := `config {
  default_content_type = false
}

request "json_no_ct" {
  url    = "http://localhost:18080/login"
  method = "POST"
  body   = {
    username = "alice"
  }
}
`
	if err := os.WriteFile(filename, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	r, err := rest.NewFile(filename)
	if err != nil {
		t.Fatal(err)
	}

	req, err := r.Request("json_no_ct")
	if err != nil {
		t.Fatal(err)
	}
	if req.Body != `{"username":"alice"}` {
		t.Fatalf("unexpected json body: %s", req.Body)
	}
	if _, ok := req.Headers["Content-Type"]; ok {
		t.Fatalf("expected no Content-Type header when default_content_type = false, got: %v", req.Headers)
	}
}

func TestLibAndHookFuncsParse(t *testing.T) {
	tmpDir := t.TempDir()
	filename := filepath.Join(tmpDir, "hooks.rest")
	content := `request "precanned" {
  url   = "http://localhost:18080/test"
  after = lib.dump
}

request "inspect_fn" {
  url   = "http://localhost:18080/test"
  after = lib::inspect_res("id", "name")
}

request "combined_list" {
  url   = "http://localhost:18080/test"
  after = [
    lib.expected,
    lib::inspect_res(["id", "name"]),
    lib::export_res({ user_id = "user.id" }),
  ]
}
`
	if err := os.WriteFile(filename, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	r, err := rest.NewFile(filename)
	if err != nil {
		t.Fatal(err)
	}

	precanned, err := r.Request("precanned")
	if err != nil {
		t.Fatal(err)
	}
	if precanned.After != "print(rest.req.dump..'\\n')\nprint(rest.res.dump)" {
		t.Fatalf("unexpected precanned after: %q", precanned.After)
	}

	inspectReq, err := r.Request("inspect_fn")
	if err != nil {
		t.Fatal(err)
	}
	if inspectReq.After != `tools.inspect_res(json.decode('"id"'), json.decode('"name"'))` {
		t.Fatalf("unexpected inspect_fn after: %q", inspectReq.After)
	}

	combined, err := r.Request("combined_list")
	if err != nil {
		t.Fatal(err)
	}
	wantCombined := "tools.expected()\n" +
		`tools.inspect_res(json.decode('["id","name"]'))` + "\n" +
		`tools.export_res(json.decode('{"user_id":"user.id"}'))`
	if combined.After != wantCombined {
		t.Fatalf("unexpected combined after:\ngot:  %q\nwant: %q", combined.After, wantCombined)
	}
}
