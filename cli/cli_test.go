package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/signatures"
)

// embeddedDate is the built-in bundle's date, so no test depends on today.
func embeddedDate(t testing.TB) time.Time {
	t.Helper()
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	d, err := time.Parse("2006-01-02", b.Version)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func runAt(now time.Time, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr, func() time.Time { return now })
	return code, stdout.String(), stderr.String()
}

// runCLI runs the command three days after the built-in bundle's date.
func runCLI(args ...string) (int, string, string) {
	d, err := signatures.Embedded()
	if err != nil {
		panic(err)
	}
	date, _ := time.Parse("2006-01-02", d.Version)
	return runAt(date.AddDate(0, 0, 3), args...)
}

func TestRun_Version(t *testing.T) {
	code, out, errOut := runCLI("version")
	if code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	if errOut != "" {
		t.Errorf("stderr not empty: %q", errOut)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("got %d lines, want 4: %q", len(lines), out)
	}
	for i, prefix := range []string{"Trustabl Discover ", "commit: ", "built:  ", "signatures: "} {
		if !strings.HasPrefix(lines[i], prefix) {
			t.Errorf("line %d %q lacks prefix %q", i, lines[i], prefix)
			continue
		}
		if strings.TrimSpace(strings.TrimPrefix(lines[i], prefix)) == "" {
			t.Errorf("line %d has an empty value: %q", i, lines[i])
		}
	}
}

func TestRun_VersionFlag(t *testing.T) {
	_, want, _ := runCLI("version")
	code, out, errOut := runCLI("--version")
	if code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	if out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}
	if errOut != "" {
		t.Errorf("stderr not empty: %q", errOut)
	}
}

func TestRun_Help(t *testing.T) {
	code, out, errOut := runCLI("--help")
	if code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	if !strings.Contains(out, "Usage:") {
		t.Errorf("help text missing Usage: %q", out)
	}
	if errOut != "" {
		t.Errorf("stderr not empty: %q", errOut)
	}
}

func TestRun_UnknownCommand(t *testing.T) {
	code, out, errOut := runCLI("verison")
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if out != "" {
		t.Errorf("stdout not empty: %q", out)
	}
	for _, want := range []string{`unknown command "verison"`, "Did you mean this?", "\tversion\n", `Run "discover --help" for usage.`} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr %q lacks %q", errOut, want)
		}
	}
}

func TestRun_UnknownFlag(t *testing.T) {
	code, out, errOut := runCLI("--verson")
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if out != "" {
		t.Errorf("stdout not empty: %q", out)
	}
	if !strings.Contains(errOut, "unknown flag: --verson") {
		t.Errorf("stderr %q lacks the unknown flag message", errOut)
	}
}

func TestRun_VersionRejectsArgs(t *testing.T) {
	code, out, errOut := runCLI("version", "extra")
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if out != "" {
		t.Errorf("stdout not empty: %q", out)
	}
	if errOut == "" {
		t.Error("stderr is empty")
	}
}

func TestRun_HelpCommand(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"help", "version"}, {"version", "--help"}} {
		code, out, errOut := runCLI(args...)
		if code != 0 {
			t.Errorf("%v: exit %d, want 0", args, code)
		}
		if !strings.Contains(out, "Usage:") {
			t.Errorf("%v: help text missing Usage: %q", args, out)
		}
		if errOut != "" {
			t.Errorf("%v: stderr not empty: %q", args, errOut)
		}
	}
}

func TestRun_HelpUnknownTopic(t *testing.T) {
	code, out, errOut := runCLI("help", "nope")
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if out != "" {
		t.Errorf("stdout not empty: %q", out)
	}
	if !strings.Contains(errOut, `unknown help topic "nope"`) {
		t.Errorf("stderr %q lacks the unknown help topic message", errOut)
	}
}

func TestRun_SubcommandUnknownFlag(t *testing.T) {
	code, out, errOut := runCLI("version", "--bogus")
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if out != "" {
		t.Errorf("stdout not empty: %q", out)
	}
	if !strings.Contains(errOut, "unknown flag: --bogus") {
		t.Errorf("stderr %q lacks the unknown flag message", errOut)
	}
}

func TestNewRootCommand_FreshTree(t *testing.T) {
	a, b := NewRootCommand(), NewRootCommand()
	if a == b {
		t.Fatal("NewRootCommand returned the same command twice")
	}
	av, _, err := a.Find([]string{"version"})
	if err != nil {
		t.Fatal(err)
	}
	bv, _, err := b.Find([]string{"version"})
	if err != nil {
		t.Fatal(err)
	}
	if av == bv {
		t.Fatal("the two trees share the version command")
	}
}

// writeSigned writes the embedded bundle with a new version and a checksum
// list into dir, and returns the bundle's path.
func writeSigned(t *testing.T, dir, version, sum string) string {
	t.Helper()
	emb, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(strings.Replace(embeddedJSON(t), `"version": "`+emb.Version+`"`, `"version": "`+version+`"`, 1))
	path := filepath.Join(dir, "signatures.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if sum == "" {
		h := sha256.Sum256(raw)
		sum = hex.EncodeToString(h[:])
	}
	if err := os.WriteFile(filepath.Join(dir, signatures.ChecksumsFile), []byte(sum+"  signatures.json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// embeddedJSON reads the embedded bundle's source from the signatures package.
func embeddedJSON(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "signatures", "signatures.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestRun_VersionShowsSignatures(t *testing.T) {
	emb, _ := signatures.Embedded()
	for _, args := range [][]string{{"version"}, {"--version"}} {
		code, out, errOut := runCLI(args...)
		if code != 0 {
			t.Fatalf("%v: exit %d, want 0", args, code)
		}
		if want := "signatures: " + emb.Version + " (3 days old)\n"; !strings.HasSuffix(out, want) {
			t.Errorf("%v: stdout %q does not end with %q", args, out, want)
		}
		if errOut != "" {
			t.Errorf("%v: stderr not empty: %q", args, errOut)
		}
	}
}

func TestRun_SignaturesNewerFile(t *testing.T) {
	path := writeSigned(t, t.TempDir(), "2099-01-01", "")
	code, out, errOut := runCLI("version", "--signatures", path)
	if code != 0 {
		t.Fatalf("exit %d, want 0; stderr %q", code, errOut)
	}
	if !strings.Contains(out, "signatures: 2099-01-01") {
		t.Errorf("stdout %q lacks the new version", out)
	}
}

func TestRun_SignaturesOlderFile(t *testing.T) {
	emb, _ := signatures.Embedded()
	path := writeSigned(t, t.TempDir(), "2020-01-01", "")
	code, out, errOut := runCLI("version", "--signatures", path)
	if code != 0 {
		t.Fatalf("exit %d, want 0; stderr %q", code, errOut)
	}
	if !strings.Contains(out, "signatures: "+emb.Version) {
		t.Errorf("stdout %q does not show the built-in version", out)
	}
	if !strings.Contains(errOut, "not newer than the built-in") {
		t.Errorf("stderr %q lacks the older-file note", errOut)
	}
}

func TestRun_SignaturesBadFile(t *testing.T) {
	bad := writeSigned(t, t.TempDir(), "2099-01-01", strings.Repeat("0", 64))
	code, out, errOut := runCLI("version", "--signatures", bad)
	if code != ExitError {
		t.Fatalf("exit %d, want 2", code)
	}
	if out != "" || !strings.Contains(errOut, "does not match") {
		t.Errorf("stdout %q, stderr %q", out, errOut)
	}
	code, _, errOut = runCLI("version", "--signatures", filepath.Join(t.TempDir(), "nope.json"))
	if code != ExitError || errOut == "" {
		t.Errorf("a missing file: exit %d, stderr %q", code, errOut)
	}
}

func TestRun_SignaturesStale(t *testing.T) {
	code, _, errOut := runAt(embeddedDate(t).AddDate(0, 0, 121), "version")
	if code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	if !strings.Contains(errOut, "the detection data is 121 days old") {
		t.Errorf("stderr %q lacks the stale warning", errOut)
	}
}

func TestRun_SignaturesFlagInHelp(t *testing.T) {
	_, out, _ := runCLI("--help")
	if !strings.Contains(out, "--signatures FILE") {
		t.Errorf("help %q lacks --signatures FILE", out)
	}
}
