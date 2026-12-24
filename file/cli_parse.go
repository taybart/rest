package file

import (
	"errors"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

type CLIFlag struct {
	Desc     string `hcl:"desc"`
	Short    string `hcl:"short"`
	Default  string `hcl:"default"`
	Bool     bool   `hcl:"bool"`
	Required bool   `hcl:"required"`
}

type CLI struct {
	// Usage is printed by -h/--help (with the flags) and fail.usage()
	Usage     *string `hcl:"usage,optional"`
	Fn        *string `hcl:"fn,optional"`
	Loop      *string `hcl:"loop,optional"`
	FnLang    string
	LoopLang  string
	Flags     map[string]CLIFlag
	FlagsBody hcl.Body `hcl:",remain"`
}

func (p *Parser) CLI() (CLI, error) {
	if p.Root.CLI == nil {
		return CLI{}, errors.New("cli block not found")
	}

	cli := p.Root.CLI
	// the remain body still has every attribute, fn/loop are only hidden from Content
	if body, ok := cli.FlagsBody.(*hclsyntax.Body); ok {
		var fnExpr, loopExpr hcl.Expression
		if attr, ok := body.Attributes["fn"]; ok {
			fnExpr = attr.Expr
		}
		if attr, ok := body.Attributes["loop"]; ok {
			loopExpr = attr.Expr
		}
		var err error
		if cli.FnLang, err = p.scriptLang(fnExpr); err != nil {
			return *cli, err
		}
		if cli.LoopLang, err = p.scriptLang(loopExpr); err != nil {
			return *cli, err
		}
	}
	if cli.FlagsBody != nil {
		cli.Flags = make(map[string]CLIFlag)
		attrs, diags := cli.FlagsBody.JustAttributes()
		if diags.HasErrors() {
			p.writeDiags(diags)
			return *cli, errors.New("error parsing cli flags")
		}
		flagsAttr, ok := attrs["flags"]
		if !ok {
			return *cli, nil // no flags defined
		}

		val, diags := flagsAttr.Expr.Value(p.Ctx)
		if diags.HasErrors() {
			p.writeDiags(diags)
			return *cli, errors.New("error evaluating flags")
		}

		if val.Type().IsObjectType() || val.Type().IsMapType() {
			for name, flagVal := range val.AsValueMap() {
				var flag CLIFlag
				if flagVal.Type().HasAttribute("desc") {
					flag.Desc = flagVal.GetAttr("desc").AsString()
				}
				if flagVal.Type().HasAttribute("short") {
					flag.Short = flagVal.GetAttr("short").AsString()
				}
				if flagVal.Type().HasAttribute("bool") {
					flag.Bool = flagVal.GetAttr("bool").True()
				}
				if flagVal.Type().HasAttribute("default") {
					flag.Default = flagVal.GetAttr("default").AsString()
				}
				if flagVal.Type().HasAttribute("required") {
					flag.Required = flagVal.GetAttr("required").True()
				}
				cli.Flags[name] = flag
			}
		}
	}
	return *cli, nil
}
