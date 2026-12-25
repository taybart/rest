package exports

import (
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	pathpkg "path"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/taybart/midnight/parse"
	"github.com/taybart/rest/file"
	"github.com/taybart/rest/pack"
)

// envVar is an env var a packed server reads
type envVar struct{ fallback bool }

var getenvCall = regexp.MustCompile(`\bos\.getenv\s*\(?\s*\\?["']([^"'\\]+)`)

// PackInfo writes what's in the packed server at path, and what it needs from where it
// runs (rest -f x.roost --list). Nothing in it is evaluated or run.
func PackInfo(w io.Writer, path string) error {
	n, err := pack.Open(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	src, err := fs.ReadFile(n.Files(), n.Entry)
	if err != nil {
		return err
	}
	f, diags := file.ParseHCL(n.Entry, src)
	if diags.HasErrors() {
		return diags
	}

	type packed struct {
		name string
		info fs.FileInfo
	}
	var files []packed
	var total int64
	env := map[string]envVar{}
	err = fs.WalkDir(n.Files(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files = append(files, packed{name, info})
		total += info.Size()
		ext := pathpkg.Ext(name)
		if ext != ".rest" && ext != ".lua" && !slices.Contains(parse.Extensions, ext) {
			return nil
		}
		src, err := fs.ReadFile(n.Files(), name)
		if err != nil {
			return err
		}
		findEnv(name, src, env)
		return nil
	})
	if err != nil {
		return err
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "%s\t%d files, %s (%s in memory)\n", path, len(files), size(info.Size()), size(total))
	fmt.Fprintf(tw, "entry\t%s\n", n.Entry)
	var routes []string
	if body, ok := f.Body.(*hclsyntax.Body); ok {
		for _, b := range body.Blocks {
			if b.Type != "server" {
				continue
			}
			for _, name := range []string{"name", "address", "directory"} {
				if attr := b.Body.Attributes[name]; attr != nil {
					fmt.Fprintf(tw, "%s\t%s\n", name, exprText(attr.Expr, f.Bytes))
				}
			}
			routes = packRoutes(b.Body)
		}
	}
	writeEnvInfo(tw, n.Manifest)
	if len(routes) > 0 {
		fmt.Fprintf(tw, "\nhandlers\n")
		for _, r := range routes {
			fmt.Fprintf(tw, "  %s\n", r)
		}
	}
	for name := range n.Env {
		if _, ok := env[name]; !ok {
			env[name] = envVar{} // (ex. read by a computed name)
		}
	}
	if len(env) > 0 {
		fmt.Fprintf(tw, "\nenv\n")
		for _, name := range slices.Sorted(maps.Keys(env)) {
			state := "not set here"
			_, packed := n.Env[name]
			if _, set := os.LookupEnv(name); packed && set {
				state = "packed, but set here (which is used)"
			} else if packed {
				state = "packed, encrypted"
			} else if os.Getenv(name) != "" {
				state = "set here"
			} else if env[name].fallback {
				state += ", has a default"
			}
			fmt.Fprintf(tw, "  %s\t%s\n", name, state)
		}
	}
	if len(n.Imports) > 0 {
		fmt.Fprintf(tw, "\nimports from outside of the folder\n")
		for _, ref := range slices.Sorted(maps.Keys(n.Imports)) {
			fmt.Fprintf(tw, "  %s\t%s\n", ref, n.Imports[ref])
		}
	}
	fmt.Fprintf(tw, "\nfiles\n")
	for _, f := range files {
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", f.name, size(f.info.Size()), f.info.ModTime().Local().Format("2006-01-02 15:04"))
	}
	if len(n.Notes) > 0 {
		fmt.Fprintf(tw, "\nnotes from packing\n")
		for _, note := range n.Notes {
			fmt.Fprintf(tw, "  %s\n", note)
		}
	}
	return tw.Flush()
}

// PackKey writes the age key for the env of the packed server at path (rest -f
// x.roost -e key), which its password opens
func PackKey(w io.Writer, path string) error {
	if !pack.Is(path) {
		return fmt.Errorf("%s isn't a packed server, only those have a key", path)
	}
	n, err := pack.Open(path)
	if err != nil {
		return err
	}
	key, err := n.Key()
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	_, err = fmt.Fprintln(w, key)
	return err
}

// packRoutes are the server's handlers, w/o the ones dynamic blocks make
// (that needs evaluating), which are noted instead
func packRoutes(server *hclsyntax.Body) []string {
	var out []string
	for _, b := range server.Blocks {
		switch {
		case b.Type == "handler" && len(b.Labels) == 2:
			out = append(out, fmt.Sprintf("%s\t%s", strings.ToUpper(b.Labels[0]), b.Labels[1]))
		case b.Type == "dynamic" && len(b.Labels) == 1 && b.Labels[0] == "handler":
			out = append(out, "(more from a dynamic block)")
		}
	}
	return out
}

// findEnv adds the env vars that are read by a literal name
func findEnv(name string, src []byte, env map[string]envVar) {
	add := func(name string, fallback bool) {
		// (one use w/o a default is enough to need it)
		if v, ok := env[name]; ok {
			fallback = fallback && v.fallback
		}
		env[name] = envVar{fallback}
	}
	for _, m := range getenvCall.FindAllSubmatch(src, -1) {
		add(string(m[1]), false)
	}
	if pathpkg.Ext(name) != ".rest" {
		return
	}
	f, diags := file.ParseHCL(name, src)
	if diags.HasErrors() {
		return
	}
	body, ok := f.Body.(*hclsyntax.Body)
	if !ok {
		return
	}
	hclsyntax.VisitAll(body, func(node hclsyntax.Node) hcl.Diagnostics {
		if call, ok := node.(*hclsyntax.FunctionCallExpr); ok && call.Name == "env" && len(call.Args) > 0 {
			if name, ok := literal(call.Args[0]); ok {
				add(name, len(call.Args) > 1)
			}
		}
		return nil
	})
}

// exprText is a literal's value, or the source of anything else
func exprText(expr hclsyntax.Expression, src []byte) string {
	if s, ok := literal(expr); ok {
		return s
	}
	return string(expr.Range().SliceBytes(src))
}

func size(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%dB", n)
	case n < 1000*1000:
		return fmt.Sprintf("%.1fKB", float64(n)/1000)
	}
	return fmt.Sprintf("%.1fMB", float64(n)/1000/1000)
}
