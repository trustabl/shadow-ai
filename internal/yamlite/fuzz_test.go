package yamlite

import (
	"reflect"
	"strings"
	"testing"
)

func FuzzParse(f *testing.F) {
	for _, s := range []string{
		agentYAML, connectorToolYAML, mcpToolYAML, flowToolYAML,
		sharePointYAML, publicSiteYAML, topicYAML, kubeconfigYAML, gkeKubeconfigYAML,
		"a: one\n  two\n\n  three\nb: \"x\n  y\"\n",
		"kind: [not, yaml",
		"a: [1, {b: c}]\n",
		"a: |\n  x\n",
		"- - a\n  - b\n",
		`{"a": [1, "b"]}`,
		"a: &x 1\nb: *x\n",
		"on: push\njobs:\n  a:\n    steps: &s\n      - uses: o/r@v1\n  b:\n    steps: *s\n",
		"a:\n\tb: 1\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		v, err := Parse(data)
		d, derr := ParseDoc(data)
		// What Parse reads, ParseDoc reads the same way, except the merge key.
		if err != nil || strings.Contains(string(data), "<<") {
			return
		}
		if derr != nil {
			t.Fatalf("Parse reads it, ParseDoc does not: %v", derr)
		}
		if !reflect.DeepEqual(v, d.Root) {
			t.Fatalf("Parse gave %#v, ParseDoc gave %#v", v, d.Root)
		}
	})
}
