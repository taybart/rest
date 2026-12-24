package file_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/taybart/rest/server"
)

func TestJobParse(t *testing.T) {
	parse := func(jobs string) (server.Config, error) {
		return parseServer(t, "server {\n  address = \":0\"\n"+jobs+"\n}")
	}
	cfg, err := parse(`
  job "both" {
    every   = "1m"
    timeout = "30s"
    fn      = "return"
  }
  handler "GET" "/" {
    fn = "return {}"
  }
  job "every" {
    every = "1m"
    fn    = <<-MN
      return
    MN
  }
  job "timeout" {
    timeout = "30s"
    fn      = "return"
  }
  dynamic "job" {
    for_each = ["x", "y"]
    labels   = [job.value]
    content {
      fn = <<-MN
        return
      MN
    }
  }`)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, j := range cfg.Jobs {
		fmt.Fprintln(&out, j.Name, j.Interval, j.Limit, j.Lang)
	}
	want := `both 1m0s 30s lua
every 1m0s 1m0s midnight
timeout 0s 30s lua
x 0s 0s midnight
y 0s 0s midnight
`
	if out.String() != want {
		t.Errorf("got:\n%swant:\n%s", out.String(), want)
	}

	for src, want := range map[string]string{
		`job "a" { every = "soon"; fn = "" }`:  `job "a": every must be a duration`,
		`job "a" { every = "0s"; fn = "" }`:    `job "a": every must be a duration`,
		`job "a" { timeout = "-1s"; fn = "" }`: `job "a": timeout must be a duration`,
	} {
		src = strings.NewReplacer("{ ", "{\n", "; ", "\n", " }", "\n}").Replace(src)
		if _, err := parse(src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", src, err)
		}
	}
	dup := "job \"a\" {\n fn = \"\"\n}\n"
	if _, err := parse(dup + dup); err == nil || !strings.Contains(err.Error(), `duplicate job "a"`) {
		t.Errorf("duplicate: got %v", err)
	}
}
