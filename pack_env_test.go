package rest_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/taybart/rest"
	"github.com/taybart/rest/exports"
	"github.com/taybart/rest/pack"
)

// unset removes env vars, and what the test sets them to
func unset(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		t.Setenv(name, "") // (puts the original back after)
		os.Unsetenv(name)
	}
}

func envSite(t *testing.T, settings string) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Cleanup(func() { pack.Use(nil); pack.AskPassword = nil })
	unset(t, pack.KeyVar, "T_ONE", "T_TWO")
	writeFiles(t, ".", map[string]string{
		"prod.env": "T_ONE=first secret\n",
		"server.rest": `server {
  address   = "localhost:0"
  directory = "public"
  pack {
    env = "public/prod.env"
    ` + settings + `
  }
  handler "GET" "/one" {
    response {
      status = 200
      body   = env("T_ONE", "none")
    }
  }
  handler "GET" "/two" { fn = "return { status = 200, body = os.getenv('T_TWO') or 'none' }" }
}`,
		// (in the served folder, to see that it's not packed)
		"public/prod.env": "T_ONE='first secret'\nexport T_TWO=second\n",
		"public/a.txt":    "a",
	})
}

func values(t *testing.T, file string) (string, error) {
	t.Helper()
	r, err := rest.NewFile(file)
	if err != nil {
		return "", err
	}
	s, err := r.Server()
	if err != nil {
		return "", err
	}
	return request(s.Server.Handler, "/one") + " " + request(s.Server.Handler, "/two"), nil
}

func keys(t *testing.T) (public, secret string) {
	t.Helper()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	return id.Recipient().String(), id.String()
}

func TestPackEnvKey(t *testing.T) {
	mine, mySecret := keys(t)
	servers, serverSecret := keys(t)
	_, otherSecret := keys(t)
	envSite(t, `recipients = ["`+mine+`", "`+servers+`"]`)

	// unpacked, it's not used
	if got, err := values(t, "server.rest"); err != nil || got != "none none" {
		t.Errorf("unpacked: %s %v", got, err)
	}
	path, log, err := packServer(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log, "encrypted 2 variables") || strings.Contains(log, "packed public/prod.env") {
		t.Errorf("log:\n%s", log)
	}
	n, err := pack.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.Files().Open("public/prod.env"); err == nil {
		t.Error("packed the plaintext file")
	}

	for name, key := range map[string]string{"none": "", "not a key": "hunter2", "another key": otherSecret} {
		t.Setenv(pack.KeyVar, key)
		_, err := values(t, path)
		if err == nil || !strings.Contains(err.Error(), pack.KeyVar) || (key != "" && strings.Contains(err.Error(), key)) {
			t.Errorf("%s: %v", name, err)
		}
		if _, ok := os.LookupEnv("T_ONE"); ok {
			t.Errorf("%s: set env vars", name)
		}
	}
	for _, key := range []string{mySecret, "# a key file\n" + serverSecret + "\n"} {
		unset(t, "T_ONE", "T_TWO")
		t.Setenv(pack.KeyVar, key)
		if got, err := values(t, path); err != nil || got != "first secret second" {
			t.Errorf("packed: %s %v", got, err)
		}
	}
	// the host's are kept
	unset(t, "T_ONE")
	t.Setenv("T_TWO", "from the host")
	if got, err := values(t, path); err != nil || got != "first secret from the host" {
		t.Errorf("w/ the host's: %s %v", got, err)
	}

	// --list doesn't need the key
	unset(t, pack.KeyVar, "T_ONE")
	var buf bytes.Buffer
	if err := exports.PackInfo(&buf, path); err != nil {
		t.Fatal(err)
	}
	info := strings.Join(strings.Fields(buf.String()), " ")
	for _, want := range []string{"env opens w/ REST_AGE_KEY", "T_ONE packed, encrypted", "T_TWO packed, but set here"} {
		if !strings.Contains(info, want) {
			t.Errorf("missing %q in\n%s", want, buf.String())
		}
	}

	// a value moved to another name
	n.Env["T_ONE"], n.Env["T_TWO"] = n.Env["T_TWO"], n.Env["T_ONE"]
	t.Setenv(pack.KeyVar, mySecret)
	if err := n.UseEnv(); err == nil || !strings.Contains(err.Error(), "another name") {
		t.Errorf("swapped: %v", err)
	}
}

func TestPackEnvPassword(t *testing.T) {
	mine, mySecret := keys(t)
	for name, settings := range map[string]string{
		"only":        `password = true`,
		"and a key":   "password = true\nrecipients = [\"" + mine + `"]`,
		"no password": `recipients = ["` + mine + `"]`,
	} {
		t.Run(name, func(t *testing.T) {
			envSite(t, settings)
			asks := 0
			var log bytes.Buffer
			err := exports.ToPack("server.rest", exports.PackOptions{Out: "x.roost", Log: &log, AskPassword: func() (string, error) {
				asks++
				if !strings.Contains(log.String(), "warning: ") {
					t.Error("asked w/o the warning")
				}
				return "correct horse", nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			if name == "no password" {
				if asks != 0 || strings.Contains(log.String(), "warning") {
					t.Errorf("asked %d times\n%s", asks, log.String())
				}
				return
			}
			var info bytes.Buffer
			if err := exports.PackInfo(&info, "x.roost"); err != nil || !strings.Contains(info.String(), "guess") || !strings.Contains(info.String(), "or a password") {
				t.Errorf("list: %v\n%s", err, info.String())
			}
			if _, err := values(t, "x.roost"); err == nil || !strings.Contains(err.Error(), "terminal") {
				t.Errorf("nobody to ask: %v", err)
			}
			for _, wrong := range []string{"wrong", ""} {
				pack.AskPassword = func() (string, error) { return wrong, nil }
				if _, err := values(t, "x.roost"); err == nil || !strings.Contains(err.Error(), "wrong password") {
					t.Errorf("%q: %v", wrong, err)
				}
			}
			pack.AskPassword = func() (string, error) { return "correct horse", nil }
			if got, err := values(t, "x.roost"); err != nil || got != "first secret second" {
				t.Errorf("w/ the password: %s %v", got, err)
			}

			// a key is used w/o asking, even a wrong one
			pack.AskPassword = func() (string, error) { return "", errors.New("asked") }
			unset(t, "T_ONE", "T_TWO")
			t.Setenv(pack.KeyVar, mySecret)
			got, err := values(t, "x.roost")
			if name == "and a key" && (err != nil || got != "first secret second") {
				t.Errorf("w/ a key: %s %v", got, err)
			}
			if name == "only" && (err == nil || !strings.Contains(err.Error(), "isn't one of the keys")) {
				t.Errorf("w/ a wrong key: %v", err)
			}
		})
	}
}

var loggedKey = regexp.MustCompile(`(?m)^REST_AGE_KEY=(AGE-SECRET-KEY-\S+)$`)

// a key that's made when packing is printed, and the password gets it back
func TestPackEnvNewKey(t *testing.T) {
	mine, _ := keys(t)
	for _, settings := range []string{``, `recipients = []`, `password = true`, "password = true\nrecipients = [\"" + mine + `"]`, `recipients = ["` + mine + `"]`} {
		envSite(t, settings)
		password := strings.Contains(settings, "password")
		ask := func() (string, error) { return "correct horse", nil }
		var log bytes.Buffer
		if err := exports.ToPack("server.rest", exports.PackOptions{Out: "x.roost", Log: &log, AskPassword: ask}); err != nil {
			t.Fatal(err)
		}
		m := loggedKey.FindStringSubmatch(log.String())
		if !password && strings.Contains(settings, mine) {
			if m != nil || strings.Contains(log.String(), "AGE-SECRET") {
				t.Errorf("%s: made a key:\n%s", settings, log.String())
			}
			continue
		}
		if m == nil {
			t.Fatalf("%s: no key in\n%s", settings, log.String())
		}
		n, err := pack.Open("x.roost")
		if err != nil {
			t.Fatal(err)
		}
		if manifest, _ := json.Marshal(n.Manifest); bytes.Contains(manifest, []byte("AGE-SECRET")) {
			t.Errorf("%s: the key is in the file", settings)
		}

		var key bytes.Buffer
		if err := exports.PackKey(&key, "x.roost"); err == nil {
			t.Errorf("%s: got the key w/o the password", settings)
		}
		pack.AskPassword = ask
		err = exports.PackKey(&key, "x.roost")
		if password && (err != nil || key.String() != m[1]+"\n") {
			t.Errorf("%s: PackKey: %q %v", settings, key.String(), err)
		}
		if !password && (err == nil || !strings.Contains(err.Error(), "wasn't packed w/ a password")) {
			t.Errorf("%s: PackKey: %v", settings, err)
		}

		pack.AskPassword = nil
		t.Setenv(pack.KeyVar, m[1])
		if got, err := values(t, "x.roost"); err != nil || got != "first secret second" {
			t.Errorf("%s: %s %v", settings, got, err)
		}
	}
	if err := exports.PackKey(&bytes.Buffer{}, "server.rest"); err == nil {
		t.Error("a key for an unpacked file")
	}
}

func TestPackEnvRefuses(t *testing.T) {
	mine, mySecret := keys(t)
	ok := `recipients = ["` + mine + `"]`
	for _, tt := range []struct{ settings, file, want string }{
		{`recipients = ["` + mySecret + `"]`, "A=1", "recipient 1 isn't an age public key"},
		{`recipients = [env("X")]`, "A=1", "isn't evaluated"},
		{`password = "hunter2"`, "A=1", "must be true or false"},
		{`password = true`, "A=1", "run it in a terminal"},
		{ok, "# nothing", "no variables"},
		{ok, "REST_AGE_KEY=x", "what opens it"},
		{ok, "\nA=hunter2 x", "public/prod.env:2: A has more after its value"},
		{ok + "\ninclude = [\"public/prod.env\"]", "A=1", "can be packed"},
	} {
		envSite(t, tt.settings)
		writeFiles(t, ".", map[string]string{"public/prod.env": tt.file})
		path, _, err := packServer(t)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s %q: %v, want %q", tt.settings, tt.file, err, tt.want)
			continue
		}
		if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), mySecret) {
			t.Errorf("a secret in the error: %v", err)
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*")); len(left) != 0 {
			t.Errorf("wrote %v", left)
		}
	}
}

func request(h http.Handler, path string) string {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Body.String()
}
