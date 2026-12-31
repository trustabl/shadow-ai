package endpoint

import "sort"

// Gap codes the endpoint scanner names in a report's not_covered set, plus
// counters that only reach the stderr summary line. Codes match
// ^[a-z0-9][a-z0-9._-]{0,63}$.
const (
	GapOutside         = "skipped_outside"
	GapUnparsed        = "skipped_unparsed"
	GapLabel           = "skipped_label"
	GapInvalid         = "skipped_invalid"
	GapOtherAccounts   = "other_accounts"
	GapLeadNoPerson    = "lead_without_person"
	GapUnloadedProfile = "registry_unloaded"
	GapServerPolicy    = "server_managed_policy"
	GapSnapSettings    = "snap_settings"
	// GapWSL is a WSL distribution whose name a code cannot hold. One it can
	// hold is "wsl.<name>".
	GapWSL = "wsl"
)

// LaterGaps returns the codes of what this release does not read on the given
// OS, sorted. They are always named in not_covered.
func LaterGaps(os string) []string {
	out := []string{
		"browser_builtin_ai", "jetbrains_bundled", "other_browsers", "other_editors",
		"parts.claude-claude.ai-connectors", "parts.claude-session-plugins", "parts.codex-plugins", "parts.codex-rules",
		"parts.cursor-marketplace-plugins", "parts.cursor-run-mode", "parts.cursor-user-rules",
		"parts.github-copilot-editor-policies", "parts.github-copilot-saved-approvals", "parts.github-copilot-settings-in-other-editors",
	}
	switch os {
	case "darwin":
		out = append(out, "safari_extensions")
	}
	sort.Strings(out)
	return out
}

// CollectorGaps returns the codes a pushed endpoint report names in
// not_covered: the later-release gaps of every OS, and WSL, whose files no scan
// of a Windows machine reads. Sorted. Every machine sends the same list, so the
// one coverage row a Console keeps per collector does not change from machine to
// machine. A machine's own gaps stay in its local report and its summary line.
func CollectorGaps() []string {
	set := map[string]bool{GapWSL: true}
	for _, os := range []string{"darwin", "linux", "windows"} {
		for _, g := range LaterGaps(os) {
			set[g] = true
		}
	}
	out := make([]string, 0, len(set))
	for g := range set {
		out = append(out, g)
	}
	sort.Strings(out)
	return out
}
