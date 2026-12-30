package code

import (
	"sort"

	"github.com/trustabl/shadow-ai/endpoint/parts"
)

const (
	maxServerLabel = 128
	maxServerNames = 64
)

// mcpServerNames returns the sorted names of the servers that an MCP client config holds
// under key. It reads the file as the machine scan does. With types, only an entry whose
// "type" is one of them is a server. Only names are kept, never commands, arguments or
// values. read is false when there can be more: the file does not parse, something in it has
// another form, or it holds too many names or one that cannot be kept.
func mcpServerNames(data []byte, format, key string, types ...string) (names []string, read bool) {
	doc, err := parts.DecodeMCP(data, format)
	if err != nil {
		return nil, false
	}
	servers, read := parts.MCPServersAt(doc, key, types...)
	seen := map[string]bool{}
	for _, s := range servers {
		switch {
		case !validLabel(s.Name, maxServerLabel):
			read = false
		case !seen[s.Name]:
			seen[s.Name] = true
			names = append(names, s.Name)
		}
	}
	sort.Strings(names)
	if len(names) > maxServerNames {
		names, read = names[:maxServerNames], false
	}
	return names, read
}
