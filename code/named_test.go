package code

import (
	"context"
	"testing"
)

// Heard gets every committer and every owner, also those that are nobody's owner
// in the result. A team and a bot are nobody.
func TestScan_Heard(t *testing.T) {
	repo := gitRepo(t, map[string]string{
		"requirements.txt": "openai-agents\n",
		"CODEOWNERS": "# lee@corp.test had this\n* dana@corp.test zoe@corp.test @mira-vance @acme/platform # @nobody\n" +
			"[Docs] @tobias-wren\n\\#notes @ravi\n",
	}, "https://github.com/acme/agents.git", []testCommit{
		{"dana@corp.test", "2026-11-20T00:00:00Z", map[string]string{"agent.py": "from agents import Agent\nhelper = Agent(name=\"helper\")\n"}},
		{"sam@corp.test", "2020-01-01T00:00:00Z", map[string]string{"b.py": "1"}},
		{"49699333+bot[bot]@users.noreply.github.com", "2026-11-26T00:00:00Z", map[string]string{"b.py": "2"}},
		{"dana@corp.test", "2026-11-27T00:00:00Z", map[string]string{"b.py": "3"}},
	})
	empty := gitRepo(t, map[string]string{"notes.txt": "x", "CODEOWNERS": "* @nobody\n"}, "", nil)
	var heard []string
	res, err := Scan(context.Background(), Options{
		Repos: []RepoInput{{Path: repo, Local: true}, {Path: empty, Local: true}}, Bundle: embeddedBundle(t), NoAnalyze: true,
		Now: scanNow, Heard: func(body []byte) { heard = append(heard, string(body)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Repos[0].Candidate == nil {
		t.Fatal("the repo is no candidate, so this test shows nothing")
	}
	const want = `{"authors":[{"name":"Test","email":"dana@corp.test"},{"name":"Test","email":"sam@corp.test"}],` +
		`"owners":[{"owner":"dana@corp.test"},{"owner":"zoe@corp.test"},{"owner":"mira-vance"},{"owner":"tobias-wren"},{"owner":"ravi"}]}`
	if len(heard) != 1 || heard[0] != want {
		t.Errorf("heard %q\nwant  %q", heard, want)
	}
}
