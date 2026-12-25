package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/taybart/args"
	"github.com/taybart/rest/file"
)

// Args that are looked at before rest's own flags are parsed, and a cli block's flags

func detectShebang() string {
	// When invoked via shebang, the script path is os.Args[1]
	// (os.Args[0] is the interpreter: "rest")
	if len(os.Args) < 2 {
		return ""
	}
	script := os.Args[1]
	f, err := os.Open(script)
	if err != nil {
		return ""
	}
	defer f.Close()

	buf := make([]byte, 2)
	if _, err := f.Read(buf); err != nil {
		return ""
	}
	if buf[0] == '#' && buf[1] == '!' {
		return script
	}
	return ""
}

func detectFileFlag() string {
	return detectFlag("-f", "--file")
}

// detectFlag is a flag's value, before the flags are parsed
func detectFlag(short, long string) string {
	for i := 1; i < len(os.Args); i++ {
		arg := os.Args[i]
		if arg == short || arg == long {
			if i+1 < len(os.Args) {
				return os.Args[i+1]
			}
		} else if v, ok := strings.CutPrefix(arg, short+"="); ok {
			return v
		} else if v, ok := strings.CutPrefix(arg, long+"="); ok {
			return v
		}
	}
	return ""
}

func stripFileFlag(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-f" || arg == "--file" {
			i++ // skip value
			continue
		}
		if strings.HasPrefix(arg, "-f=") || strings.HasPrefix(arg, "--file=") {
			continue
		}
		out = append(out, arg)
	}
	return out
}

func hasHelpFlag(args []string) bool {
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			return true
		}
	}
	return false
}

func hasFlagsOverride(args []string) bool {
	for _, arg := range args {
		if arg == "--flags" || arg == "-flags" {
			return true
		}
	}
	return false
}

func hasListFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--list" || arg == "-list" {
			return true
		}
	}
	return false
}

func getReservedFlags(a args.App) map[string]bool {
	reserved := map[string]bool{
		"help": true,
		"h":    true,
	}
	for name, arg := range a.Args {
		reserved[name] = true
		if arg.Short != "" {
			reserved[arg.Short] = true
		}
	}
	return reserved
}

func parseCLIFlagsWithArgs(flags map[string]file.CLIFlag, reserved map[string]bool) (map[string]string, []string, bool, error) {
	cliApp := args.App{
		Args: make(map[string]*args.Arg, len(flags)),
	}
	for name, flagDef := range flags {
		if reserved != nil {
			if reserved[name] {
				return nil, nil, false, fmt.Errorf("cli flag %q conflicts with a built-in flag", name)
			}
			if flagDef.Short != "" && reserved[flagDef.Short] {
				return nil, nil, false, fmt.Errorf("cli short flag %q conflicts with a built-in flag", flagDef.Short)
			}
		} else {
			if name == "help" || name == "h" {
				return nil, nil, false, fmt.Errorf("cli flag %q conflicts with help flag", name)
			}
			if flagDef.Short == "h" {
				return nil, nil, false, fmt.Errorf("cli short flag %q conflicts with help flag", flagDef.Short)
			}
		}
		arg := &args.Arg{
			Short:    flagDef.Short,
			Help:     flagDef.Desc,
			Required: flagDef.Required,
		}
		if flagDef.Bool {
			arg.Default = false
		} else if flagDef.Default != "" {
			arg.Default = flagDef.Default
		}
		cliApp.Args[name] = arg
	}

	if err := cliApp.Parse(); err != nil {
		if errors.Is(err, args.ErrUsageRequested) {
			return nil, nil, true, nil
		}
		return nil, nil, false, err
	}

	parsed := make(map[string]string)
	for name, flagDef := range flags {
		arg := cliApp.Get(name)
		if arg == nil {
			continue
		}
		if flagDef.Bool {
			if arg.Bool() {
				parsed[name] = "true"
			}
		} else if arg.IsSet() {
			parsed[name] = arg.String()
		}
	}

	restArgs := extractRemainingArgs(os.Args[1:], flags, reserved != nil)
	return parsed, restArgs, false, nil
}

func extractRemainingArgs(rawArgs []string, flags map[string]file.CLIFlag, includeBuiltins bool) []string {
	needsValue := make(map[string]bool)
	doesNotNeedValue := make(map[string]bool)

	if includeBuiltins {
		for name, arg := range a.Args {
			isBool := false
			if _, ok := arg.Default.(bool); ok {
				isBool = true
			}
			if !isBool {
				needsValue[name] = true
				if arg.Short != "" {
					needsValue[arg.Short] = true
				}
				if arg.DoesNotNeedValue {
					doesNotNeedValue[name] = true
					if arg.Short != "" {
						doesNotNeedValue[arg.Short] = true
					}
				}
			}
		}
	}

	for name, flagDef := range flags {
		if !flagDef.Bool {
			needsValue[name] = true
			if flagDef.Short != "" {
				needsValue[flagDef.Short] = true
			}
		}
	}

	var rest []string
	for i := 0; i < len(rawArgs); i++ {
		v := rawArgs[i]
		if v == "--" {
			rest = append(rest, rawArgs[i+1:]...)
			break
		}
		if strings.HasPrefix(v, "-") && len(v) > 1 {
			name := strings.TrimLeft(v, "-")
			hasEquals := false
			if idx := strings.IndexByte(name, '='); idx != -1 {
				name = name[:idx]
				hasEquals = true
			}
			if !hasEquals && needsValue[name] {
				if i+1 < len(rawArgs) {
					if doesNotNeedValue[name] && strings.HasPrefix(rawArgs[i+1], "-") {
						continue
					}
					i++ // skip flag value
				}
			}
			continue
		}
		rest = append(rest, v)
	}
	return rest
}
