package schema

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRepoName(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/acme-agents/support-agent":      "github.com/acme-agents/support-agent",
		"https://github.com/Acme-Agents/Support-Agent.git/": "github.com/acme-agents/support-agent",
		"git@github.com:acme/agent.git":                     "github.com/acme/agent",
		"github.com/acme/agent":                             "github.com/acme/agent",
		"https://gitlab.com/group/sub/agent":                "gitlab.com/group/sub/agent",
	} {
		got, ok := RepoName(raw)
		assertTrue(t, ok, raw)
		assertEqual(t, want, got, raw)
	}
	for _, bad := range []string{
		"", "https://github.com/acme", "https://user:pw@github.com/acme/agent", "https://github.com:8443/acme/agent",
		"https://github.com/acme/agent?ref=main", "file:///srv/acme/agent", "not a repo", "https://github.com/acme/agent#x",
	} {
		_, ok := RepoName(bad)
		assertFalse(t, ok, bad)
	}
}

// A clone, an image label, a trace and the scan of an organization each give an address of
// their own for one repo.
func TestRepoName_OneNameForARepo(t *testing.T) {
	for want, addresses := range map[string][]string{
		"dev.azure.com/acme/platform/tools": {
			"dev.azure.com/acme/platform/tools",
			"https://dev.azure.com/acme/platform/_git/tools",
			"https://dev.azure.com/Acme/Platform/_git/Tools/",
			"git@ssh.dev.azure.com:v3/acme/platform/tools",
			"git@ssh.dev.azure.com-work:v3/acme/platform/tools",
			"ssh://ssh.dev.azure.com/v3/acme/platform/tools",
			"git@vs-ssh.visualstudio.com:v3/acme/platform/tools",
			"https://acme.visualstudio.com/platform/_git/tools",
			"https://acme.visualstudio.com/DefaultCollection/platform/_git/tools",
		},
		// The repo has the name of its project.
		"dev.azure.com/acme/tools/tools": {
			"https://dev.azure.com/acme/_git/tools",
			"https://dev.azure.com/acme/tools/_git/tools",
			"git@ssh.dev.azure.com:v3/acme/tools/tools",
			"https://acme.visualstudio.com/_git/tools",
			"https://acme.visualstudio.com/DefaultCollection/_git/tools",
		},
		"dev.azure.com/acme/agent-platform/my-tools": {
			"https://dev.azure.com/acme/Agent%20Platform/_git/My%20Tools",
			"git@ssh.dev.azure.com:v3/acme/Agent%20Platform/My%20Tools",
			"https://acme.visualstudio.com/Agent%20Platform/_git/My%20Tools",
		},
		"github.com/acme/tools": {
			"ssh://ssh.github.com/acme/tools.git", "https://www.github.com/acme/tools",
			"git@github.com-work:acme/tools.git", "git@github.com-acme-corp:acme/tools.git", "github.com-work/acme/tools",
		},
		"github.com-login.test/acme/tools": {"https://github.com-login.test/acme/tools"},
		"git-lab.corp-net/acme/tools":      {"git@git-lab.corp-net:acme/tools.git"},
		// An address in another form keeps what it says.
		"vs-ssh.visualstudio.com/platform/_ssh/tools": {"ssh://vs-ssh.visualstudio.com/platform/_ssh/tools"},
		"acme.visualstudio.com/_ssh/tools":            {"ssh://acme.visualstudio.com/_ssh/tools"},
		"dev.azure.com/acme/platform/_git/tools/x":    {"https://dev.azure.com/acme/platform/_git/tools/x"},
		"gitlab.com/acme/ai/tools":                    {"ssh://altssh.gitlab.com/acme/ai/tools.git"},
		"bitbucket.org/acme/tools":                    {"ssh://altssh.bitbucket.org/acme/tools.git"},
	} {
		for _, address := range addresses {
			got, ok := RepoName(address)
			assertTrue(t, ok, address)
			assertEqual(t, want, got, address)
		}
	}
	// Names that a repo fingerprint cannot spell.
	for _, bad := range []string{
		"https://dev.azure.com/acme/Agents%20(old)/_git/tools", "https://dev.azure.com/acme/100%25/_git/tools",
		"https://dev.azure.com/acme/A%2520B/_git/tools", "https://dev.azure.com/", "git@ssh.dev.azure.com:", "https://acme.visualstudio.com/",
	} {
		_, ok := RepoName(bad)
		assertFalse(t, ok, bad)
	}
}

// A workload's evidence may name the repo its image was built from, as host and path
// only; an image may sit on a registry with a port.
func TestParseReport_AWorkloadNamesItsSourceRepo(t *testing.T) {
	sha := strings.Repeat("cd", 32)
	report := func(evidence map[string]any) []byte {
		o := map[string]any{
			"schema_version": "1", "kind": KindAgent, "collector": "cluster-kubernetes", "source": "cluster:prod-1",
			"observed_at": "2026-11-09T02:14:00Z", "layer": 2, "agent_type": "workload", "name": "support-agent",
			"fingerprint": "image:sha256:" + sha, "confidence": 90, "evidence": evidence,
		}
		raw, err := json.Marshal(map[string]any{"schema_version": "1", "collector": "cluster-kubernetes", "reported_at": "2026-11-09T02:15:00Z", "observations": []any{o}})
		requireNoError(t, err)
		return raw
	}
	now := time.Date(2026, 11, 9, 2, 15, 0, 0, time.UTC)
	ok := map[string]any{"kind": "workload", "workload": "deployment/support-agent", "cluster": "prod-1", "namespace": "agents",
		"image": "l11-registry:5000/support-agent@sha256:" + sha, "source": "github.com/acme-agents/support-agent"}
	_, refused := ParseReport(report(ok), now)
	assertEmpty(t, refused)

	for _, source := range []string{"https://github.com/acme/agent", "github.com/Acme/Agent", "github.com/acme", "github.com/acme/agent?x=1"} {
		bad := map[string]any{"kind": "workload", "workload": "deployment/support-agent", "source": source}
		_, refused := ParseReport(report(bad), now)
		assertNotEmpty(t, refused, source)
	}
}
