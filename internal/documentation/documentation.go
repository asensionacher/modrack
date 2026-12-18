package moduledocs

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/zclconf/go-cty/cty"
)

type Input struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Default     string `json:"default"`
	Required    bool   `json:"required"`
	Sensitive   bool   `json:"sensitive"`
}

type Output struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Sensitive   bool   `json:"sensitive"`
}

type Document struct {
	Readme   string   `json:"readme"`
	Inputs   []Input  `json:"inputs"`
	Outputs  []Output `json:"outputs"`
	Warnings []string `json:"warnings"`
}

var blockSchema = &hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{
	{Type: "variable", LabelNames: []string{"name"}},
	{Type: "output", LabelNames: []string{"name"}},
}}

var attributeSchema = &hcl.BodySchema{Attributes: []hcl.AttributeSchema{
	{Name: "description"}, {Name: "type"}, {Name: "default"}, {Name: "sensitive"},
}}

func Parse(files map[string][]byte) Document {
	doc := Document{Inputs: []Input{}, Outputs: []Output{}, Warnings: []string{}}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, wanted := range []string{"readme.md", "readme.markdown", "readme"} {
		for _, name := range names {
			if strings.ToLower(name) == wanted {
				doc.Readme = string(files[name])
				break
			}
		}
		if doc.Readme != "" {
			break
		}
	}
	for _, name := range names {
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".tf") && !strings.HasSuffix(lower, ".tf.json") {
			continue
		}
		src := files[name]
		parser := hclparse.NewParser()
		var file *hcl.File
		var diagnostics hcl.Diagnostics
		if strings.HasSuffix(lower, ".tf.json") {
			file, diagnostics = parser.ParseJSON(src, name)
		} else {
			file, diagnostics = parser.ParseHCL(src, name)
		}
		if diagnostics.HasErrors() {
			doc.Warnings = append(doc.Warnings, "Could not parse "+name+".")
			continue
		}
		content, _, diagnostics := file.Body.PartialContent(blockSchema)
		if diagnostics.HasErrors() {
			doc.Warnings = append(doc.Warnings, "Could not read declarations in "+name+".")
			continue
		}
		for _, block := range content.Blocks {
			attributes, _, diagnostics := block.Body.PartialContent(attributeSchema)
			if diagnostics.HasErrors() {
				doc.Warnings = append(doc.Warnings, "Could not read a declaration in "+name+".")
				continue
			}
			attrs := attributes.Attributes
			description := stringValue(attrs["description"], src)
			sensitive := boolValue(attrs["sensitive"])
			if block.Type == "variable" {
				input := Input{Name: block.Labels[0], Description: description, Type: "any", Required: attrs["default"] == nil, Sensitive: sensitive}
				if attr := attrs["type"]; attr != nil {
					input.Type = expression(attr, src)
					if strings.HasSuffix(lower, ".tf.json") {
						var typeName string
						if json.Unmarshal([]byte(input.Type), &typeName) == nil {
							input.Type = typeName
						}
					}
				}
				if attr := attrs["default"]; attr != nil {
					if sensitive {
						input.Default = "(sensitive)"
					} else {
						input.Default = expression(attr, src)
					}
				}
				doc.Inputs = append(doc.Inputs, input)
			} else {
				doc.Outputs = append(doc.Outputs, Output{Name: block.Labels[0], Description: description, Sensitive: sensitive})
			}
		}
	}
	sort.SliceStable(doc.Inputs, func(i, j int) bool { return doc.Inputs[i].Name < doc.Inputs[j].Name })
	sort.SliceStable(doc.Outputs, func(i, j int) bool { return doc.Outputs[i].Name < doc.Outputs[j].Name })
	return doc
}

func expression(attr *hcl.Attribute, src []byte) string {
	r := attr.Expr.Range()
	if r.Start.Byte < 0 || r.End.Byte > len(src) || r.End.Byte < r.Start.Byte {
		return ""
	}
	return strings.TrimSpace(string(src[r.Start.Byte:r.End.Byte]))
}

func stringValue(attr *hcl.Attribute, src []byte) string {
	if attr == nil {
		return ""
	}
	value, diagnostics := attr.Expr.Value(nil)
	if !diagnostics.HasErrors() && value.IsKnown() && !value.IsNull() && value.Type().Equals(cty.String) {
		return value.AsString()
	}
	return expression(attr, src)
}

func boolValue(attr *hcl.Attribute) bool {
	if attr == nil {
		return false
	}
	value, diagnostics := attr.Expr.Value(nil)
	return !diagnostics.HasErrors() && value.IsKnown() && !value.IsNull() && value.Type().Equals(cty.Bool) && value.True()
}
