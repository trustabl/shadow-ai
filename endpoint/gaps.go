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
)

// LaterGaps returns the codes of what a later release will cover on the
// given OS, sorted. They are always named in not_covered.
func LaterGaps(os string) []string {
	out := []string{
		"browser_builtin_ai", "jetbrains_bundled", "other_browsers",
		"parts.gemini-cli", "parts.vscode", "parts.cursor", "parts.codex-hooks",
	}
	switch os {
	case "darwin":
		out = append(out, "safari_extensions")
	case "windows":
		out = append(out, "msix", "wsl")
	case "linux":
		out = append(out, "rpm", "snap", "flatpak")
	}
	sort.Strings(out)
	return out
}

// CollectorGaps returns the codes a pushed endpoint report names in
// not_covered: the later-release gaps of every OS, sorted. Every machine sends the
// same list, so the one coverage row a Console keeps per collector does not
// change from machine to machine. A machine's own gaps stay in its local
// report and its summary line.
func CollectorGaps() []string {
	set := map[string]bool{}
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
