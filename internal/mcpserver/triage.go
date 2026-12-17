package mcpserver

import (
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

// triageLabelNames is mailbox.TriageLabels as prose: "A, B, C or D".
func triageLabelNames() string {
	l := mailbox.TriageLabels
	return strings.Join(l[:len(l)-1], ", ") + " or " + l[len(l)-1]
}

// inputSchema is the input schema inferred from In with the given property descriptions
// replaced, for descriptions built at run time, such as ones naming the Triage labels.
func inputSchema[In any](descriptions map[string]string) *jsonschema.Schema {
	s, err := jsonschema.For[In](nil)
	if err != nil {
		panic("mcpserver: input schema: " + err.Error())
	}
	for name, d := range descriptions {
		p, ok := s.Properties[name]
		if !ok {
			panic("mcpserver: input schema has no property " + name)
		}
		p.Description = d
	}
	return s
}
