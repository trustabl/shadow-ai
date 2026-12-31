package e2e

import (
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connectors/kubernetes/kubetest"
	"github.com/trustabl/shadow-ai/schema"
)

// A container is an agent when its image was built from a repo with an agent in its code,
// also when that repo is one given with --repo. An agent that only a workflow of the repo
// starts runs in CI, so it makes no container one.
func TestRun_ContainerBuiltFromALocalRepo(t *testing.T) {
	workflow := t.TempDir()
	writeFiles(t, workflow, map[string]string{".github/workflows/review.yml": "on: pull_request\njobs:\n  review:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: anthropics/claude-code-action@v1\n"})
	hermeticGit(t)
	git(t, workflow, "init", "-q", "-b", "main")
	git(t, workflow, "remote", "add", "origin", "https://github.com/acme/support-agents.git")
	git(t, workflow, "add", "-A")
	commit(t, workflow, "a repo with an agent in its workflow only")

	for name, tc := range map[string]struct {
		repo string
		want bool
	}{
		"an agent in its code":     {copyRepo(t), true},
		"an agent in its workflow": {workflow, false},
	} {
		t.Run(name, func(t *testing.T) {
			reg := kubetest.NewRegistry("acme/web", map[string]string{"org.opencontainers.image.source": "https://github.com/acme/support-agents"})
			defer reg.Close()
			f := kubetest.Sample()
			for _, p := range f.Pods {
				if strings.HasPrefix(p["metadata"].(map[string]any)["name"].(string), "web-") {
					for _, cs := range p["status"].(map[string]any)["containerStatuses"].([]any) {
						cs.(map[string]any)["imageID"] = reg.Host() + "/acme/web@" + reg.Digest
					}
				}
			}
			cluster := kubetest.NewServer(f)
			defer cluster.Close()

			o, fake := base(t)
			o.repos, o.analyzer = []string{tc.repo}, useFakeAnalyzer(t)
			o.jobs = pick(fake, "cluster-kubernetes")
			o.jobs[0].Settings = map[string]string{
				"name": "lab", "api_url": cluster.URL, "ca_file": cluster.CAFile(t),
				"token_file": kubetest.TokenFile(t, kubetest.SampleToken), "registries": "http://" + reg.Host(),
			}
			r := discover(t, o).report
			inCode, web := 0, 0
			for _, obs := range r.Observations {
				switch {
				case obs.Kind == schema.KindAgent && obs.Connector == "code":
					inCode++
				case obs.Connector == "cluster-kubernetes" && obs.Evidence["source"] == "github.com/acme/support-agents":
					web++
					if obs.Confidence != 90 {
						t.Errorf("confidence %d", obs.Confidence)
					}
				}
			}
			if inCode == 0 || (web == 1) != tc.want {
				t.Errorf("%d agents of the repo and %d containers built from it are listed", inCode, web)
			}
		})
	}
}
