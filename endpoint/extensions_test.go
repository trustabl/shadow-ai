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
