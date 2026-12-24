package exports

import (
	"maps"
	"os/exec"
	"strings"
	"testing"
)

func TestParseEnvFile(t *testing.T) {
	src := "# comment\r\n\nA=1\r\nexport B=two # comment\n  C='it is $literal # \\n'\n" +
		`D="a \"quote\" \$5 \n"` + "\nE=\nF=\"-----BEGIN\nkey\n-----END\"\nG=x#y\nH=postgres://u:p@host/db?a=1\nA=again"
	want := map[string]string{
		"A": "again", "B": "two", "C": `it is $literal # \n`, "D": `a "quote" $5 \n`, "E": "",
		"F": "-----BEGIN\nkey\n-----END", "G": "x#y", "H": "postgres://u:p@host/db?a=1",
	}
	got, err := parseEnvFile(src)
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("%q %v", got, err)
	}
	// the same as a shell
	if sh, err := exec.LookPath("sh"); err == nil {
		for name, value := range got {
			script := strings.ReplaceAll(src, "\r\n", "\n") + "\nprintf %s \"$" + name + `"`
			if out, err := exec.Command(sh, "-c", script).Output(); err != nil || string(out) != value {
				t.Errorf("%s: sh has %q, not %q (%v)", name, out, value, err)
			}
		}
	}

	for src, line := range map[string]string{
		"A = secret": "1:", "secret": "1:", "\nA=$secret": "2:", "A=\"$secret\"": "1:", "A=\"`secret`\"": "1:",
		"A='x\ny'\nB='secret": "3:", "A=\"secret": "1:", "A=secret secret": "1:", "A='secret'x": "1:", `A=sec\ret`: "1:", "1A=secret": "1:",
	} {
		_, err := parseEnvFile(src)
		if err == nil || !strings.HasPrefix(err.Error(), line) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: %v", src, err)
		}
	}
}
