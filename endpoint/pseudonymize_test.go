package endpoint

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/pseudonym"
	"github.com/trustabl/shadow-ai/schema"
)

// Each system keeps names in places of its own, such as the Linux systems on a
// Windows machine. A pseudonymized report has none of them.
func TestPseudonymize_EachSystem(t *testing.T) {
	// What people call their skills, subagents and Linux systems.
	names := strings.NewReplacer("triage", "danas-triage", "review", "review_for_lee", `"Ubuntu"`, `"Dana-Dev-0142"`)
	word := regexp.MustCompile(`(?i)dana|(?:^|[^a-z])lee(?:[^a-z]|$)|0142`)
	for _, osName := range []string{"darwin", "linux", "windows"} {
		t.Run(osName, func(t *testing.T) {
			from, dir := filepath.Join("testdata", osName), t.TempDir()
			err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				if !strings.Contains(string(data), "\x00") {
					data = []byte(names.Replace(string(data)))
				}
				to := filepath.Join(dir, names.Replace(strings.TrimPrefix(p, from)))
				if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
					return err
				}
				return os.WriteFile(to, data, 0o600)
			})
			if err != nil {
				t.Fatal(err)
			}
			env := fixtureEnv(t, osName, dir)
			_, out, canon := scanFixture(t, env, "")
			want := []string{"danas-triage", "review_for_lee", "dana@corp.test", "dev-0142"}
			if osName == "windows" {
				want = append(want, "wsl.dana-dev-0142")
			}
			for _, name := range want {
				if !strings.Contains(string(canon), name) {
					t.Errorf("the plain report does not hold %q, so this test shows nothing for it", name)
				}
			}

			r := pseudonym.New()
			r.LearnHome(env.Current.Path)
			replaced, err := r.Report(out.Report).Canonical()
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range word.FindAllIndex(replaced, -1) {
				t.Errorf("the report holds a name: %s", replaced[max(0, m[0]-60):min(len(replaced), m[1]+40)])
			}
			if _, refused := schema.ParseReport(replaced, time.Now()); len(refused) != 0 {
				t.Errorf("the replaced report does not read back: %+v", refused)
			}
		})
	}
}
