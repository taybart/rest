package exports

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/taybart/rest/pack"
	"github.com/zclconf/go-cty/cty"
)

// packEnv is pack { env = ".env.prod" }: a file of env vars that's packed
// encrypted (see pack/env.go)
type packEnv struct {
	path       string
	recipients []string
	password   bool
}

const passwordWarning = "its env opens w/ a password: anyone who gets the file can guess at it for as long as they like, so use a long one (or only recipients)"

// parsePackEnv reads the pack block's env settings (nil if there are none).
// Like the rest of packing, they aren't evaluated
func parsePackEnv(body *hclsyntax.Body) (*packEnv, error) {
	env, recipients, password := body.Attributes["env"], body.Attributes["recipients"], body.Attributes["password"]
	if env == nil {
		if recipients != nil || password != nil {
			return nil, errors.New("pack: recipients and password are for env = \"<file>\", which is missing")
		}
		return nil, nil
	}
	e := &packEnv{}
	var ok bool
	if e.path, ok = literal(env.Expr); !ok || e.path == "" {
		return nil, fmt.Errorf("%s: env must be a path (it isn't evaluated)", at(env.Expr))
	}
	if recipients != nil {
		var err error
		if e.recipients, err = literalList(recipients.Expr, "recipients", "age public keys"); err != nil {
			return nil, err
		}
	}
	if password != nil {
		v, diags := password.Expr.Value(nil)
		if diags.HasErrors() || v.IsNull() || v.Type() != cty.Bool {
			return nil, fmt.Errorf("%s: password must be true or false, it's asked for when packing", at(password.Expr))
		}
		e.password = v.True()
	}
	return e, nil
}

// encrypt puts the file's vars in m. If a key was made for them it's returned
func (e *packEnv) encrypt(m *pack.Manifest, opts PackOptions) (key string, err error) {
	src, err := os.ReadFile(e.path)
	if err != nil {
		return "", err
	}
	vars, err := parseEnvFile(string(src))
	if err != nil {
		return "", fmt.Errorf("%s:%w", e.path, err)
	}
	if len(vars) == 0 {
		return "", fmt.Errorf("%s has no variables", e.path)
	}
	if _, ok := vars[pack.KeyVar]; ok {
		return "", fmt.Errorf("%s has %s in it, which is what opens it", e.path, pack.KeyVar)
	}
	password := ""
	if e.password {
		if opts.AskPassword == nil {
			return "", errors.New("password = true asks for the password, run it in a terminal")
		}
		if opts.Log != nil {
			fmt.Fprintf(opts.Log, "warning: %s\n", passwordWarning)
		}
		if password, err = opts.AskPassword(); err != nil {
			return "", err
		}
		if password == "" {
			return "", errors.New("the password can't be empty")
		}
		m.Notes = append(m.Notes, passwordWarning)
	}
	if key, err = m.EncryptEnv(vars, e.recipients, password); err != nil {
		return "", err
	}
	if opts.Log != nil {
		fmt.Fprintf(opts.Log, "encrypted %d variables from %s\n", len(vars), e.path)
	}
	return key, nil
}

// logKey prints the key that was made for the env. (Only here: it's never in the
// notes, they're packed)
func (e *packEnv) logKey(w io.Writer, key string) {
	fmt.Fprintf(w, "\nthis key opens its env, keep it secret:\n%s=%s\n", pack.KeyVar, key)
	if !e.password {
		fmt.Fprintln(w, "it isn't saved anywhere else")
	}
	fmt.Fprintln(w, "each time it's packed there's a new one, use recipients to keep using the same key")
}

var envName = regexp.MustCompile(`^(?:export[ \t]+)?([A-Za-z_][A-Za-z0-9_]*)=`)

// parseEnvFile reads NAME=value lines, w/ what a shell that sources the file
// would make of them. What needs a shell ($X, `cmd`) is an error, and never
// something else than it'd be there. Errors start w/ the line, and don't have
// the value.
func parseEnvFile(src string) (map[string]string, error) {
	src = strings.ReplaceAll(strings.TrimPrefix(src, "\ufeff"), "\r\n", "\n")
	vars := map[string]string{}
	for rest := src; rest != ""; {
		line := 1 + strings.Count(src[:len(src)-len(rest)], "\n")
		fail := func(format string, args ...any) (map[string]string, error) {
			return nil, fmt.Errorf("%d: %s", line, fmt.Sprintf(format, args...))
		}
		rest = strings.TrimLeft(rest, " \t")
		if rest == "" || rest[0] == '\n' || rest[0] == '#' {
			_, rest, _ = strings.Cut(rest, "\n")
			continue
		}
		m := envName.FindStringSubmatch(rest)
		if m == nil {
			return fail("not NAME=value (w/o spaces around the =)")
		}
		name := m[1]
		rest = rest[len(m[0]):]

		var value string
		var err error
		switch {
		case strings.HasPrefix(rest, "'"):
			var ok bool
			if value, rest, ok = strings.Cut(rest[1:], "'"); !ok {
				return fail("%s has no closing '", name)
			}
		case strings.HasPrefix(rest, `"`):
			if value, rest, err = doubleQuoted(rest[1:]); err != nil {
				return fail("%s %v", name, err)
			}
		default:
			end := strings.IndexAny(rest, " \t\n")
			if end < 0 {
				end = len(rest)
			}
			value, rest = rest[:end], rest[end:]
			if strings.ContainsAny(value, "$`\\'\"") {
				return fail("%s has a $, quote, ` or \\ in it, put it in single quotes", name)
			}
		}
		after, next, _ := strings.Cut(rest, "\n")
		trimmed := strings.TrimLeft(after, " \t")
		if trimmed != "" && (trimmed == after || trimmed[0] != '#') {
			return fail("%s has more after its value, put all of it in quotes", name)
		}
		vars[name], rest = value, next
	}
	return vars, nil
}

// doubleQuoted is src up to the closing ", and what's after it
func doubleQuoted(src string) (value, rest string, err error) {
	var b strings.Builder
	for i := 0; i < len(src); i++ {
		switch c := src[i]; c {
		case '"':
			return b.String(), src[i+1:], nil
		case '$', '`':
			return "", "", fmt.Errorf("has a %c in double quotes, use single quotes (or \\%c)", c, c)
		case '\\':
			if i+1 < len(src) && strings.IndexByte("\"\\$`\n", src[i+1]) >= 0 {
				i++
				if src[i] != '\n' {
					b.WriteByte(src[i])
				}
				continue
			}
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return "", "", errors.New(`has no closing "`)
}

// writeEnvInfo is PackInfo's line on how a packed env opens
func writeEnvInfo(w io.Writer, m pack.Manifest) {
	if len(m.Env) == 0 {
		return
	}
	how := pack.KeyVar
	if m.EnvKey != "" {
		how += ", or a password"
	}
	fmt.Fprintf(w, "env opens w/\t%s\n", how)
}
