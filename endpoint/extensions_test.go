package endpoint

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

func TestExtensions(t *testing.T) {
	env, root := testEnv(t, "darwin")
	writeTree(t, root, map[string]string{
		"Users/dana/.vscode/extensions/anthropic.claude-code-2.0.1-darwin-arm64/": "",
		"Users/dana/.vscode/extensions/acme.other-tool-1.0.0/":                    "",
	})
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "/Users/dana", Person: true}}
	got := s.extensions()
	if len(got) != 1 || got[0].Home == nil {
		t.Fatalf("got %+v", got)
	}
	want := schema.Evidence{"kind": "ide_extension", "extension": "anthropic.claude-code",
		"publisher": "anthropic", "version": "2.0.1", "ide": "vscode"}
	if !reflect.DeepEqual(got[0].Evidence, want) {
		t.Fatalf("evidence %v", got[0].Evidence)
	}
}

// An editor deletes the folder of an extension that was removed or updated only when it
// starts again. Until then .obsolete names it.
func TestExtensions_Removed(t *testing.T) {
	for name, c := range map[string]struct {
		marks string
		want  []string
	}{
		"updated":      {`{"anthropic.claude-code-2.0.1-darwin-arm64":true}`, []string{"2.0.9"}},
		"other case":   {`{"Anthropic.claude-code-2.0.1-darwin-arm64":true}`, []string{"2.0.9"}},
		"both removed": {`{"anthropic.claude-code-2.0.1-darwin-arm64":true,"anthropic.claude-code-2.0.9-darwin-arm64":true}`, nil},
		"not a mark":   {`{"anthropic.claude-code-2.0.1-darwin-arm64":false}`, []string{"2.0.1", "2.0.9"}},
		"not a list":   {`["anthropic.claude-code-2.0.1-darwin-arm64"]`, []string{"2.0.1", "2.0.9"}},
		"broken":       {`{"anthropic.claude-code-2.0.1-darwin-arm64":true`, []string{"2.0.1", "2.0.9"}},
	} {
		env, root := testEnv(t, "darwin")
		writeTree(t, root, map[string]string{
			"Users/dana/.cursor/extensions/anthropic.claude-code-2.0.1-darwin-arm64/": "",
			"Users/dana/.cursor/extensions/anthropic.claude-code-2.0.9-darwin-arm64/": "",
			"Users/dana/.cursor/extensions/.obsolete":                                 c.marks,
		})
		s := newTestScanner(t, env)
		s.homes = []Home{{Account: "dana", Path: "/Users/dana", Person: true}}
		var got []string
		for _, f := range s.extensions() {
			got = append(got, f.Version)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
}

// An editor built on VS Code keeps its extensions in folders of its own.
func TestExtensions_Editors(t *testing.T) {
	want := map[string]string{}
	files := map[string]string{}
	for dir, ide := range map[string]string{
		".vscode-server-insiders": "vscode", ".vscode-oss": "vscodium", ".local/share/code-server": "code_server",
		".cursor-server": "cursor", ".windsurf": "windsurf", ".devin": "windsurf", ".trae-cn": "trae",
		".antigravity-ide": "antigravity", ".kiro": "kiro", ".qoder": "qoder", ".positron-server": "positron",
	} {
		v := fmt.Sprintf("4.1.%d", len(want))
		want[v] = ide
		files["home/dana/"+dir+"/extensions/saoudrizwan.claude-dev-"+v+"-universal/"] = ""
	}
	env, root := testEnv(t, "linux")
	writeTree(t, root, files)
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "/home/dana", Person: true}}
	got := map[string]string{}
	for _, f := range s.extensions() {
		got[f.Version] = f.Evidence["ide"].(string)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
