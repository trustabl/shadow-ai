package endpoint

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestReportPath(t *testing.T) {
	h := &Home{Account: "dana", Path: "C:/Users/dana"}
	if got := reportPath("C:/Users/Dana/.claude/x", h); got != "~/.claude/x" {
		t.Errorf("got %q", got)
	}
	if got := reportPath("/opt/homebrew/x", &Home{Path: "/Users/dana"}); got != "/opt/homebrew/x" {
		t.Errorf("got %q", got)
	}
	if got := reportPath(`C:\Program Files\x`, nil); got != "C:/Program Files/x" {
		t.Errorf("got %q", got)
	}
}

func TestValidLabel(t *testing.T) {
	for _, ok := range []string{"review", "Code Review (beta)"} {
		if !validLabel(ok, 200) {
			t.Errorf("%q should pass", ok)
		}
	}
	for _, bad := range []string{"a<b", "a\nb", strings.Repeat("a", 201), "rocket \U0001F680", ""} {
		if validLabel(bad, 200) {
			t.Errorf("%q should fail", bad)
		}
	}
	if validTool("Bash(git:*)") || !validTool("Bash") {
		t.Error("tool rule")
	}
	if !validVersion("1.2.3-beta+1") || validVersion("-1") || validVersion("") {
		t.Error("version rule")
	}
}

func TestLaterGaps(t *testing.T) {
	want := []string{"browser_builtin_ai", "jetbrains_bundled", "other_browsers", "other_editors",
		"parts.claude-claude.ai-connectors", "parts.claude-session-plugins", "parts.codex-plugins", "parts.codex-rules",
		"parts.cursor-marketplace-plugins", "parts.cursor-run-mode", "parts.cursor-user-rules",
		"parts.github-copilot-editor-policies", "parts.github-copilot-saved-approvals", "parts.github-copilot-settings-in-other-editors"}
	if got := LaterGaps("linux"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	if len(LaterGaps("windows")) != len(want) || len(LaterGaps("darwin")) != len(want)+1 {
		t.Error("counts")
	}
}

// A push names the same gaps from every machine: each OS's later-release gaps
// and WSL, once.
func TestCollectorGaps(t *testing.T) {
	got := CollectorGaps()
	if !sort.StringsAreSorted(got) {
		t.Errorf("not sorted: %v", got)
	}
	seen := map[string]bool{}
	for _, g := range got {
		if seen[g] {
			t.Errorf("%q twice", g)
		}
		seen[g] = true
		if !gapCode.MatchString(g) {
			t.Errorf("%q is not a gap code", g)
		}
	}
	for _, os := range []string{"darwin", "linux", "windows"} {
		for _, g := range LaterGaps(os) {
			if !seen[g] {
				t.Errorf("lacks %s's %q", os, g)
			}
		}
	}
	if len(got) != 16 || !seen[GapWSL] {
		t.Errorf("got %d gaps, want 16 with %q: %v", len(got), GapWSL, got)
	}
}

func TestScannerPaths(t *testing.T) {
	env, _ := testEnv(t, "windows")
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "C:/Users/dana"}}
	if got := s.homePath(s.homes[0], "~/.claude/x"); got != "C:/Users/dana/.claude/x" {
		t.Errorf("homePath %q", got)
	}
	if got := s.machinePath("%ProgramFiles%/x"); got != "C:/Program Files/x" {
		t.Errorf("machinePath %q", got)
	}
	if got := s.machinePath("/etc/x"); got != "/etc/x" {
		t.Errorf("machinePath %q", got)
	}
	if h := s.homeOf(`c:\USERS\Dana\.claude`); h == nil || h.Account != "dana" {
		t.Errorf("homeOf %v", h)
	}
	if s.homeOf("C:/Users/danaX/a") != nil {
		t.Error("prefix must end at a slash")
	}
	if !osMatches(nil, "linux") || !osMatches([]string{"linux"}, "linux") || osMatches([]string{"darwin"}, "linux") {
		t.Error("osMatches")
	}
}
