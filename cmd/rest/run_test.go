package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// the test binary is rest itself w/ this set: what's served or parsed is global
const asRest = "REST_TEST_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(asRest) != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

var hits = regexp.MustCompile(`hit /\w+;`)

// which mode a command line runs, most of all when it could be more than one:
// the order they're checked in matters
func TestRunModes(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "hit %s;", r.URL.Path)
	}))
	t.Cleanup(ts.Close) // (after the parallel tests)

	dir := t.TempDir()
	write := func(name, src string) {
		t.Helper()
		src = strings.ReplaceAll(src, "$URL", ts.URL)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// (serving fails right away, w/ the port in the error)
	server := `server {
  name    = "site"
  address = "localhost:99999"
  %s
  handler "GET" "/{$}" { fn = "return { status = 200, body = 'home' }" }
}
request "one" { url = "$URL/one" }
request "two" { url = "$URL/two" }
test "passes" {
  order = ["one"]
}
`
	write("server.rest", "#!/usr/bin/env rest\n"+fmt.Sprintf(server, ""))
	write("locked.rest", fmt.Sprintf(server, `pack { env = "prod.env" }`))
	write("prod.env", "A=1\n")
	write("requests.rest", "request \"one\" { url = \"$URL/one\" }\nrequest \"two\" { url = \"$URL/two\" }\n")
	cli := `%s
cli {
  usage = "my tool"
  flags = {
    who = { desc = "who", short = "w" }
  }
  fn = "print('cli ' .. (cli.who or 'nobody') .. ' ' .. cli.rest:string())"
}
request "one" { url = "$URL/one" }
`
	write("cli.rest", "#!/usr/bin/env rest\n"+fmt.Sprintf(cli, ""))
	write("noflags.rest", "#!/usr/bin/env rest\n"+fmt.Sprintf(cli, "config { no_flags = true }"))
	write("noflags_requests.rest", "config { no_flags = true }\nrequest \"one\" { url = \"$URL/one\" }\n")

	rest := func(stdin string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(os.Args[0], args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), asRest+"=1", "REST_AGE_KEY=")
		cmd.Stdin = strings.NewReader(stdin)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		_ = cmd.Run()
		return out.String(), cmd.ProcessState.ExitCode()
	}
	for _, name := range []string{"server", "locked"} {
		if out, code := rest("", "-f", name+".rest", "-e", "roost"); code != 0 {
			t.Fatal(out)
		}
	}

	const serves, one = "99999", "hit /one;"
	const both = "hit /one; hit /two;" // (w/o the headers between them)
	for _, tt := range []struct {
		args  string
		stdin string
		code  int
		want  string
		not   string
	}{
		// serving
		{args: "-s -f server.rest", code: 1, want: serves, not: "hit"},
		{args: "-s -f server.rest -e static", code: 1, want: serves},
		{args: "-s -f server.rest --list", code: 1, want: serves},
		{args: "-s -f server.rest -l one", code: 1, want: serves, not: "hit"},
		{args: "-s -f server.rest --cors", code: 1, want: "--cors doesn't apply"},
		{args: "-s -f server.rest --dev", code: 1, want: serves},
		{args: "-s -f server.roost", code: 1, want: serves},
		{args: "-s -f server.roost --dev", code: 1, want: "--dev is for working on a site"},
		{args: "-s -f nope.rest", code: 1, want: "nope.rest"},
		{args: "-s -a localhost:99999", code: 1, want: serves},
		{args: "-s --dev", code: 1, want: "--dev serves a file"},
		{args: "-s --proxy localhost:1 -d .", code: 1, want: "--proxy can't be used"},
		// packed servers, w/o running or opening them
		{args: "-s -f server.roost --list", want: "handlers", not: "listen"},
		{args: "-s -f locked.roost --list", want: "packed, encrypted"},
		{args: "-f locked.roost -e key", code: 1, want: "wasn't packed w/ a password"},
		{args: "-s -f locked.roost -e key", code: 1, want: "wasn't packed w/ a password"},
		{args: "-f server.rest -e key", code: 1, want: "isn't a packed server"},
		{args: "-s -f locked.roost", code: 1, want: "set REST_AGE_KEY"},
		{args: "-f locked.roost", code: 1, want: "set REST_AGE_KEY", not: "hit"},
		{args: "-s -f locked.roost -h", want: "Server:", not: "REST_AGE_KEY"},
		// exporting
		{args: "-e systemd", want: "ExecStart"},
		{args: "-f server.rest -e systemd", want: "rest@site"},
		{args: "-f server.rest -e static --out site", want: "/ -> site"},
		{args: "-f server.rest -e roost --out x.roost", want: "x.roost: 1 files"},
		{args: "-f server.roost -e roost", code: 1, want: "already packed"},
		{args: "-f server.rest -e curl --out x", code: 1, want: "--out is for -e static"},
		{args: "-f server.rest -e curl -l one", want: "curl", not: "hit"},
		{args: "-f server.rest -e ls", want: "roost"},
		// running
		{args: "-f server.rest", want: both, not: serves},
		{args: "-f server.roost", want: both, not: serves},
		{args: "server.rest", want: both},
		{args: "-f requests.rest -l two", want: "hit /two;", not: one},
		{args: "-f requests.rest -b 0", want: one, not: "/two"},
		{args: "-f requests.rest -b 0 -l two", want: one, not: "/two"},
		{args: "-f requests.rest --list", want: "one", not: "hit"},
		{args: "-f server.rest --list -l one", want: `test "passes"`, not: "hit"},
		{args: "-f server.rest -T", want: "passes", not: "/two"},
		{args: "-f server.rest -T --list", want: "pass", not: `test "passes"`},
		{args: "-f server.rest -S", code: 1, want: "socket"},
		{args: "", stdin: "request \"one\" { url = \"$URL/one\" }", want: one},
		{args: "-f nope.rest", code: 1, want: "nope.rest"},
		// clis
		{args: "-f cli.rest -w me", want: "cli me", not: "hit"},
		{args: "cli.rest -w me", want: "cli me"},
		{args: "cli.rest -h", want: "my tool", not: "Server:"},
		{args: "cli.rest -h --flags", want: "Server:", not: "my tool"},
		{args: "-f cli.rest --flags", want: one, not: "cli "},
		{args: "-f cli.rest -l one", want: one, not: "cli "},
		{args: "noflags.rest -w me -l x", want: "cli me x"},
		{args: "noflags.rest -w me a b", want: "cli me a b"},
		{args: "-f noflags.rest a", want: "cli nobody a"},
		{args: "noflags.rest --help", want: "my tool"},
		{args: "--flags -f noflags.rest -l one", want: one, not: "cli "},
		{args: "-f noflags_requests.rest --list", want: one},
		// the rest
		{args: "--help", want: "Server:"},
		{args: "--new made", want: "made"},
		{args: "--new made2 -i nope.json", code: 1, want: "nope.json"},
	} {
		t.Run(tt.args, func(t *testing.T) {
			t.Parallel()
			out, code := rest(strings.ReplaceAll(tt.stdin, "$URL", ts.URL), strings.Fields(tt.args)...)
			if tt.want == both {
				out = strings.Join(hits.FindAllString(out, -1), " ")
			}
			if code != tt.code || !strings.Contains(out, tt.want) || (tt.not != "" && strings.Contains(out, tt.not)) {
				t.Errorf("exit %d, want %d w/ %q, w/o %q\n%s", code, tt.code, tt.want, tt.not, out)
			}
		})
	}
}
