package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/taybart/args"
	"github.com/taybart/log"
	"github.com/taybart/rest"
	"github.com/taybart/rest/exports"
	"github.com/taybart/rest/file"
	"github.com/taybart/rest/imports"
	restlua "github.com/taybart/rest/lua"
	"github.com/taybart/rest/pack"
	"github.com/taybart/rest/scaffold"
	"golang.org/x/term"
)

func main() {
	if err := run(); err != nil {
		var failure *restlua.Failure
		if errors.As(err, &failure) {
			printFailure(failure)
			os.Exit(failure.Code)
		}
		log.Error(err)
		os.Exit(1)
	}
}

// target is the file rest was given
type target struct {
	path string
	// shebang is true if it was run itself (./x.rest)
	shebang bool
	packed  bool
	// file is it parsed, nil if it doesn't (loading it again has the error) or
	// it doesn't need to be
	file *rest.Rest
}

// findTarget parses the file before rest's flags are parsed: its config can
// turn those off, and its cli has its own help
func findTarget() (target, error) {
	t := target{path: detectShebang()}
	if t.path != "" {
		t.shebang = true
	} else {
		t.path = detectFileFlag()
	}
	t.packed = isPacked(t.path)
	if t.path == "" || t.path == "-" {
		return t, nil
	}
	// (these don't evaluate a packed server)
	if t.packed && (hasListFlag(os.Args[1:]) || detectFlag("-e", "--export") == "key") {
		return t, nil
	}
	help := hasHelpFlag(os.Args[1:])
	if !help {
		pack.AskPassword = passwordAsker(askPassword)
	}
	f, err := rest.NewFile(t.path)
	switch {
	case err == nil:
		t.file = f
	case t.packed && !help:
		// (loading it again would ask for its password again)
		return t, err
	}
	return t, nil
}

// load is the file, parsed again if it didn't the first time
func (t target) load() (*rest.Rest, error) {
	if t.file != nil {
		return t.file, nil
	}
	return rest.NewFile(c.File)
}

// run picks what to do. The order matters: ./x.roost has -s in it, so what else
// it can do (--list, -e key) is before serving
func run() error {
	log.SetNoTime()

	t, err := findTarget()
	if err != nil {
		return err
	}
	if t.file != nil && !hasFlagsOverride(os.Args[1:]) {
		if t.file.Parser.Config.NoFlags {
			return runNoFlags(t)
		}
		// a cli's help is its own
		if t.file.Parser.Root.CLI != nil && hasHelpFlag(os.Args[1:]) {
			return cliHelp(t.file, a.Usage)
		}
	}
	// If invoked via shebang, inject -f with the script path
	// unless the user already provided -f
	if t.shebang && detectFileFlag() == "" {
		os.Args = append([]string{os.Args[0], "-f", t.path}, os.Args[2:]...)
	}

	if err := a.Parse(); err != nil {
		if errors.Is(err, args.ErrUsageRequested) {
			return nil
		}
		return err
	}
	if err := a.Marshal(&c); err != nil {
		return err
	}
	if c.Version {
		printVersion()
		return nil
	}
	log.UseColors(!c.NoColor)
	if c.Verbose {
		log.SetLevel(log.TRACE)
	}

	hasFile := a.UserSet("file")
	switch {
	case c.Import != "":
		return importSpec(c.Import, c.Side, c.Addr)
	case c.New != "":
		return scaffold.Static(c.New, os.Stdout)
	case c.List && hasFile && isPacked(c.File):
		return packInfo()
	case c.Export == "key" && hasFile:
		return packKey()
	case c.Serve && hasFile:
		return serveFile(t)
	case c.Serve:
		return serveFlags()
	case c.Export == "systemd" && !hasFile:
		// the unit is the same for every site, w/ -f it checks the file and names
		// the site in the install comment
		return exports.ToSystemd(os.Stdout, "")
	case !hasFile && term.IsTerminal(int(os.Stdin.Fd())):
		fmt.Printf("%smissing required flag -f <file> %s\n\n", log.BoldRed, log.Reset)
		a.Usage()
		return nil
	case !hasFile:
		c.File = "-"
	}
	if c.Export == pack.Name { // (before parsing: packing doesn't evaluate the file)
		return packFile()
	}
	f, err := t.load()
	if err != nil {
		return err
	}
	if c.Export != "" || c.Out != "" {
		return export(f)
	}
	return runFile(f)
}

// runNoFlags runs a file w/ config { no_flags = true }: its cli gets every flag
func runNoFlags(t target) error {
	if t.shebang {
		os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
	} else {
		os.Args = append([]string{os.Args[0]}, stripFileFlag(os.Args[1:])...)
	}
	if t.file.Parser.Root.CLI == nil {
		return t.file.RunFile(false)
	}
	if hasHelpFlag(os.Args[1:]) {
		return cliHelp(t.file, func() {
			fmt.Println("no usage or flags to show, add usage = \"...\" to the cli block")
		})
	}
	return runCLI(t.file, nil)
}

// cliHelp prints the help of the file's cli, or calls none if it doesn't have any
func cliHelp(f *rest.Rest, none func()) error {
	cli, err := f.Parser.CLI()
	if err != nil {
		return err
	}
	if !printCLIHelp(os.Stdout, cli) {
		none()
	}
	return nil
}

// runCLI runs the file's cli. reserved are flags that it can't have
func runCLI(f *rest.Rest, reserved map[string]bool) error {
	cli, err := f.Parser.CLI()
	if err != nil {
		return err
	}
	flags, rest, help, err := parseCLIFlagsWithArgs(cli.Flags, reserved)
	if err != nil || help {
		return err
	}
	return runCLITool(f, cli, flags, rest)
}

// export is -e, for what needs the file parsed
func export(f *rest.Rest) error {
	if c.Export == "static" {
		return f.ExportStatic(os.Stdout, c.Out)
	}
	if c.Out != "" {
		return errors.New("--out is for -e static and -e " + pack.Name)
	}
	log.Debugf("exporting file %s to %s\n", c.File, c.Export)
	return f.Export(c.Export, c.Label, c.Block)
}

// runFile runs (or lists) the file's requests, tests, socket, or cli
func runFile(f *rest.Rest) error {
	switch {
	case a.Get("socket").Provided:
		log.Debug("running socket block on file", c.File)
		return f.RunSocket(c.Socket)
	case a.Get("test").Provided:
		log.Debug("running tests on file", c.File)
		return f.RunTests(c.Test)
	case c.List:
		for _, b := range f.Requests {
			fmt.Println(b.Label)
		}
		for _, t := range f.Parser.Root.Tests {
			fmt.Printf("test %q\n", t.Label)
		}
		return nil
	case c.Block >= 0:
		log.Debug("running block", c.Block, "on file", c.File)
		return f.RunIndex(c.Block)
	case c.Label != "":
		log.Debug("running request", c.Label, "on file", c.File)
		return f.RunLabel(c.Label)
	case f.Parser.Root.CLI != nil && !c.Flags:
		return runCLI(f, getReservedFlags(a))
	}
	log.Debug("running file", c.File)
	return f.RunFile(c.IgnoreFail)
}

/*** packed servers ***/

// isPacked is whether path is a packed server, or a folder w/ one
func isPacked(path string) bool {
	path, err := file.Resolve(path)
	return err == nil && path != "" && pack.Is(path)
}

func packInfo() error {
	path, err := file.Resolve(c.File)
	if err != nil {
		return err
	}
	return exports.PackInfo(os.Stdout, path)
}

func packKey() error {
	path, err := file.Resolve(c.File)
	if err != nil {
		return err
	}
	pack.AskPassword = passwordAsker(askPassword)
	return exports.PackKey(os.Stdout, path)
}

func packFile() error {
	path, err := file.Resolve(c.File)
	if err != nil {
		return err
	}
	return exports.ToPack(path, exports.PackOptions{
		Out: c.Out, Log: os.Stdout, AskPassword: passwordAsker(askNewPassword),
	})
}

func importSpec(file, side, addr string) error {
	var spec []byte
	var err error
	if file == "-" {
		spec, err = io.ReadAll(os.Stdin)
	} else {
		spec, err = os.ReadFile(file)
	}
	if err != nil {
		return err
	}
	out, err := imports.FromOpenAPI(spec, imports.Options{Side: imports.Side(side), Addr: addr})
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(out)
	return err
}
