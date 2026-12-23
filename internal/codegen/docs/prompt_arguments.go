package docs

import (
	"fmt"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/semantic"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

// PromptArgument is what a client is told of an argument of a prompt.
type PromptArgument struct {
	Name, Description string
	Required          bool
}

// PromptArguments returns the arguments of each prompt in proj's mcp blocks: the
// fields of its request in the order of the design, but for the @sensitive ones.
func PromptArguments(proj *semantic.Project) (map[*ast.Method][]PromptArgument, error) {
	arguments := map[*ast.Method][]PromptArgument{}
	for pkgName, block := range proj.MCPBlocks() {
		r := semantic.NewResolver(proj, pkgName)
		for _, prompt := range block.Methods {
			if prompt.Verb != ast.VerbPrompt {
				continue
			}
			for _, rf := range semantic.RequestFields(prompt, proj.Packages[pkgName], r, nil) {
				if rf.Binding == wire.BindSensitive {
					continue
				}
				text, err := argumentText(rf, r)
				if err != nil {
					return nil, fmt.Errorf("arguments of prompt %s.%s: %w", block.Primary.Name, prompt.Name, err)
				}
				arguments[prompt] = append(arguments[prompt], PromptArgument{
					Name:        wire.WireName(rf.Field, wire.BindQuery),
					Description: text,
					Required:    rf.SpecRequired,
				})
			}
		}
	}
	return arguments, nil
}

// argumentText returns the [fieldText] of rf, then the values of its enum and its
// default, which no schema tells the user of a prompt. An optional argument given
// empty is one left out, so it is told of an empty value only as its default.
func argumentText(rf semantic.ResolvedField, r *semantic.Resolver) (string, error) {
	f := rf.Field
	text := fieldText(f, r)
	def, ok := semantic.ResolveDefaultValue(f, r)
	if ed := r.LookupEnum(f.Type.Named.Name.String()); ed != nil {
		lines := []string{"One of:"}
		for _, v := range ed.EnumValues() {
			line := enumValueText(v)
			if semantic.EnumMemberWireString(v) == "" {
				if !rf.SpecRequired && def != "" {
					continue
				}
				line = "(empty) = " + v.Name + line
			}
			lines = append(lines, line)
		}
		text = appendDescription(text, strings.Join(lines, "\n"))
	}
	if !ok || def == "" {
		return text, nil
	}
	value, isText := def.(string)
	if !isText {
		var err error
		if value, err = jsonText(def); err != nil {
			return "", err
		}
	}
	return appendDescription(text, "Default: "+value), nil
}
