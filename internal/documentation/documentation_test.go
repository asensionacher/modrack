package moduledocs

import (
	"strings"
	"testing"
)

func TestParseTerraformDocumentation(t *testing.T) {
	files := map[string][]byte{
		"README.md": []byte("# Module\n\nUsage instructions."),
		"main.tf": []byte(`
variable "region" {
  description = "Cloud region"
  type = string
}
variable "config" {
  type = object({ name = string, enabled = bool })
  default = {
    name = "example"
    enabled = true
  }
}
variable "secret" {
  sensitive = true
  default = "private"
}
output "id" {
  description = "Resource identifier"
  value = aws_resource.example.id
}
`),
		"other.tf.json": []byte(`{"variable":{"count":{"description":"Number of instances","type":"number","default":2}},"output":{"ip":{"value":"${aws_instance.main.public_ip}","sensitive":true}}}`),
		"broken.tf":     []byte(`variable "broken" {`),
	}
	doc := Parse(files)
	if !strings.HasPrefix(doc.Readme, "# Module") || len(doc.Inputs) != 4 || len(doc.Outputs) != 2 || len(doc.Warnings) != 1 {
		t.Fatalf("unexpected documentation: %+v", doc)
	}
	if doc.Inputs[0].Name != "config" || !strings.Contains(doc.Inputs[0].Default, `name = "example"`) || doc.Inputs[0].Required {
		t.Fatalf("complex default: %+v", doc.Inputs[0])
	}
	if doc.Inputs[1].Name != "count" || doc.Inputs[1].Default != "2" || doc.Inputs[1].Description != "Number of instances" || doc.Inputs[1].Type != "number" {
		t.Fatalf("JSON input: %+v", doc.Inputs[1])
	}
	if doc.Inputs[2].Name != "region" || !doc.Inputs[2].Required || doc.Inputs[2].Type != "string" {
		t.Fatalf("required input: %+v", doc.Inputs[2])
	}
	if doc.Inputs[3].Name != "secret" || doc.Inputs[3].Default != "(sensitive)" {
		t.Fatalf("sensitive default: %+v", doc.Inputs[3])
	}
	if doc.Outputs[0].Description != "Resource identifier" || !doc.Outputs[1].Sensitive {
		t.Fatalf("outputs: %+v", doc.Outputs)
	}
}
