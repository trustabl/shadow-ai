package endpoint

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/trustabl/shadow-ai/signatures"
)

var extFolder = regexp.MustCompile(`^([a-z0-9][a-z0-9-]*)\.([a-z0-9][a-z0-9._-]*?)-(\d+\.\d+\.\d+[0-9A-Za-z.+-]*)$`)

var extPlatform = regexp.MustCompile(`-(universal|alpine|darwin|linux|win32|web)(-[a-z0-9]+)?$`)

// extEditors holds the folders in a home that VS Code, and each editor built on it, keeps
// its extensions in. An editor can have more than one: another name or release line of it,
// and the server it runs on the machine somebody works on from another. An editor that is
// not here is not looked into, and docs/endpoint.md names those that are.
var extEditors = []struct {
	ide  string
	dirs []string
}{
	{"vscode", []string{".vscode", ".vscode-insiders", ".vscode-server", ".vscode-server-insiders"}},
	{"vscodium", []string{".vscode-oss", ".vscodium-insiders", ".vscodium-server", ".vscodium-server-insiders"}},
	{"code_server", []string{".local/share/code-server"}},
	{"cursor", []string{".cursor", ".cursor-server"}},
	// Windsurf is now called Devin Desktop, and a new install uses the new name.
	{"windsurf", []string{".windsurf", ".windsurf-server", ".windsurf-next", ".windsurf-next-server",
		".devin", ".devin-server"}},
	{"trae", []string{".trae", ".trae-cn", ".trae-server"}},
	{"antigravity", []string{".antigravity", ".antigravity-server", ".antigravity-ide", ".antigravity-ide-server"}},
	{"kiro", []string{".kiro", ".kiro-server"}},
	{"qoder", []string{".qoder", ".qoder-server"}},
	{"positron", []string{".positron", ".positron-server"}},
}

// extensions finds editor extensions in each home.
func (s *scanner) extensions() []Finding {
	var out []Finding
	for i := range s.homes {
		h := &s.homes[i]
		s.fs.Account(h.Account, h.Path)
		for _, e := range extEditors {
			for _, dir := range e.dirs {
				root := s.homePath(*h, "~/"+dir) + "/extensions"
				var found []Finding
				var folders []string
				for _, p := range s.glob(root+"/*", "extensions") {
					if f, ok := s.extension(appBase(p), e.ide); ok {
						f.Home = h
						found, folders = append(found, f), append(folders, strings.ToLower(appBase(p)))
					}
				}
				if len(found) == 0 {
					continue
				}
				removed := s.extRemoved(root)
				for i, f := range found {
					if !removed[folders[i]] {
						out = append(out, f)
					}
				}
			}
		}
	}
	return out
}

// extRemoved holds the folders, in lower case, of the extensions that the editor removed
// or replaced by a newer version. It deletes them only when it starts again, and until
// then the file .obsolete beside them names them.
func (s *scanner) extRemoved(root string) map[string]bool {
	var marks map[string]any
	data, err := s.fs.ReadFile(root+"/.obsolete", "extensions")
	if err != nil || json.Unmarshal(data, &marks) != nil {
		return nil
	}
	out := map[string]bool{}
	for folder, mark := range marks {
		if mark == true {
			out[strings.ToLower(folder)] = true
		}
	}
	return out
}

// extension reads one extension from the name of its folder, which holds the publisher, the
// name and the version. It answers only for an extension the bundle knows.
func (s *scanner) extension(folder, ide string) (Finding, bool) {
	mm := extFolder.FindStringSubmatch(strings.ToLower(folder))
	if mm == nil {
		return Finding{}, false
	}
	ver := extPlatform.ReplaceAllString(mm[3], "")
	id := mm[1] + "." + mm[2]
	m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowExtension, Name: id,
		Publisher: mm[1], Version: ver})
	if !ok {
		return Finding{}, false
	}
	v := appVersion(m, ver)
	return Finding{Product: m.Product, Version: v,
		Evidence: appEvidence("ide_extension", "extension", id, "publisher", mm[1], "version", v, "ide", ide)}, true
}
