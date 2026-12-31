package kubernetes_test

import (
	"bytes"
	"context"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/workloads"
	"github.com/trustabl/shadow-ai/connectors/kubernetes"
	"github.com/trustabl/shadow-ai/connectors/kubernetes/kubetest"
	"github.com/trustabl/shadow-ai/schema"
)

// explicit is the settings of a pass that names the cluster itself.
func explicit(t *testing.T, s *kubetest.Server) map[string]string {
	t.Helper()
	return map[string]string{
		"name":       "lab",
		"api_url":    s.URL,
		"ca_file":    s.CAFile(t),
		"token_file": kubetest.TokenFile(t, kubetest.SampleToken),
	}
}

func sync(t *testing.T, settings map[string]string, view connector.RunView) (*connector.Output, error) {
	t.Helper()
	in := connectortest.Input(settings, nil)
	if view != nil {
		in.Run = view
	}
	return syncInput(t, in)
}

// syncInput does one pass, and holds Check to it: it says beforehand what a pass
// refuses in its settings, in the same words, and nothing else.
func syncInput(t *testing.T, in connector.Input) (*connector.Output, error) {
	t.Helper()
	before := kubernetes.New().Check(in)
	out, err := kubernetes.New().Sync(context.Background(), in)
	var want string
	if p := connector.ProblemOf(err); err != nil && p.Code == connector.CodeNotConnected {
		want = p.Message
	}
	if got := connector.ProblemOf(before); (before != nil) != (want != "") || before != nil && (got.Message != want || got.Code != connector.CodeNotConnected) {
		t.Errorf("Check says %v, the pass %v", before, err)
	}
	return out, err
}

func mustSync(t *testing.T, settings map[string]string, view connector.RunView) *connector.Output {
	t.Helper()
	out, err := sync(t, settings, view)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	connectortest.Check(t, kubernetes.New().Info(), out)
	return out
}

func byWorkload(out *connector.Output) map[string]schema.Observation {
	m := map[string]schema.Observation{}
	for _, o := range out.Observations {
		m[o.Evidence["workload"].(string)] = o
	}
	return m
}

func gapNames(out *connector.Output) []string {
	var names []string
	for _, g := range out.SortedGaps() {
		names = append(names, g.Name)
	}
	return names
}

func hasGap(out *connector.Output, name string) bool {
	for _, g := range out.Gaps {
		if g.Name == name {
			return true
		}
	}
	return false
}

// setImage points every pod of a workload at another image.
func setImage(f kubetest.Fixture, podPrefix, image string) {
	for _, p := range f.Pods {
		if strings.HasPrefix(p["metadata"].(map[string]any)["name"].(string), podPrefix) {
			for _, cs := range p["status"].(map[string]any)["containerStatuses"].([]any) {
				cs.(map[string]any)["imageID"] = image
			}
		}
	}
}

func problemCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	return connector.ProblemOf(err).Code
}

func TestInfo_IsValid(t *testing.T) {
	info := kubernetes.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.ID != "cluster-kubernetes" || kubernetes.ID != "cluster-kubernetes" {
		t.Errorf("id = %q", info.ID)
	}
	if len(info.Spec.Credentials) != 0 {
		t.Error("a cluster has no credential form: its files stay with the user")
	}
	if len(info.Needs) != 1 || info.Needs[0] != connector.NeedRepos {
		t.Errorf("needs = %v", info.Needs)
	}
	if field, why := connector.CheckSettings(info.Spec, map[string]string{"kubeconfig": "config", "registries": "ghcr.io,registry.corp.test:5000"}, nil); why != "" {
		t.Errorf("spec refuses registry hosts: %s %s", field, why)
	}
	if field, _ := connector.CheckSettings(info.Spec, map[string]string{"kubeconfig": "config", "registries": "ghcr.io,ghcr.io/acme"}, nil); field != "settings.registries" {
		t.Error("spec takes a registry with a path, which a pass refuses")
	}
}

// On what a real k3s cluster listed: each agent among the workloads is an
// observation by its image's digest. A deployment's replicas are one sighting,
// a cron job is named through its job, an owner's annotation makes an MCP
// server, a model provider's key by name makes an agent, and a workload with no
// sign, or the cluster's own system pods, are not reported.
func TestSync_ReportsTheClustersAgents(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	out := mustSync(t, explicit(t, s), nil)

	all := byWorkload(out)
	if len(out.Observations) != 3 {
		t.Fatalf("observations = %d, want 3 (support-agent's two replicas are one sighting)", len(out.Observations))
	}
	agent := all["deployment/support-agent"]
	if agent.Fingerprint != "image:sha256:4a2225c775a2e8735f73d9e61fa1aade5a26554e8ea6dd088bf3c2b7b86d05db" {
		t.Errorf("fingerprint = %q", agent.Fingerprint)
	}
	if agent.Name != "support-agent" || agent.AgentType != "workload" || agent.Layer != 2 || agent.Confidence != 70 ||
		agent.Source != "cluster:lab" || agent.Role != schema.RoleFound {
		t.Errorf("agent = %+v", agent)
	}
	for k, want := range map[string]string{"kind": "workload", "workload": "deployment/support-agent", "cluster": "lab",
		"namespace": "agents", "image": kubetest.SampleAgentImage} {
		if agent.Evidence[k] != want {
			t.Errorf("evidence[%s] = %v, want %s", k, agent.Evidence[k], want)
		}
	}
	// Its own resource names the agent: the container in its workload, in
	// this cluster. The image only links it to its code.
	if !slices.Equal(agent.Keys, []string{agent.Fingerprint, "resource:kubernetes:lab/agents/deployment/support-agent/agent"}) {
		t.Errorf("keys = %v", agent.Keys)
	}

	mcp := all["deployment/ticket-mcp"]
	if mcp.AgentType != "mcp_server" || mcp.Confidence != 100 || mcp.Fingerprint != "image:"+kubetest.SampleBusybox {
		t.Errorf("mcp = %+v", mcp)
	}
	if cron := all["cronjob/nightly-summarizer"]; cron.Confidence != 70 {
		t.Errorf("cron = %+v", cron)
	}
	for _, w := range []string{"deployment/web", "deployment/coredns"} {
		if _, ok := all[w]; ok {
			t.Errorf("%s is reported but carries no sign", w)
		}
	}
	// No registry is named: no label is read and none is unread.
	if hasGap(out, workloads.GapImageLabelsUnread) {
		t.Errorf("gaps = %v", gapNames(out))
	}
	if out.Read < 2 {
		t.Errorf("read = %d", out.Read)
	}
	if strings.Contains(strings.Join(gapNames(out), ","), "placeholder-not-a-key") {
		t.Error("a key's value is read")
	}
}

// Two containers of a pod that run one image are two agents, and a container
// with no sign beside them is none.
func TestSync_ContainersThatShareAnImageAreTwoAgents(t *testing.T) {
	f := kubetest.Sample()
	for _, p := range f.Pods {
		meta := p["metadata"].(map[string]any)
		if !strings.HasPrefix(meta["name"].(string), "support-agent") {
			continue
		}
		meta["annotations"] = map[string]any{"trustabl.ai/agent": "planner,writer"}
		status := p["status"].(map[string]any)
		first := status["containerStatuses"].([]any)[0].(map[string]any)
		var specs, statuses []any
		for _, name := range []string{"writer", "helper", "planner"} {
			specs = append(specs, map[string]any{"name": name, "image": first["image"]})
			ct := maps.Clone(first)
			ct["name"] = name
			statuses = append(statuses, ct)
		}
		p["spec"].(map[string]any)["containers"], status["containerStatuses"] = specs, statuses
	}
	s := kubetest.NewServer(f)
	defer s.Close()
	var keys, names []string
	for _, o := range mustSync(t, explicit(t, s), nil).Observations {
		if o.Evidence["workload"] == "deployment/support-agent" {
			keys, names = append(keys, o.Keys[1]), append(names, o.Name)
		}
	}
	crew := "resource:kubernetes:lab/agents/deployment/support-agent/"
	if !slices.Equal(keys, []string{crew + "planner", crew + "writer"}) {
		t.Errorf("keys = %v", keys)
	}
	if !slices.Equal(names, []string{"support-agent/planner", "support-agent/writer"}) {
		t.Errorf("names = %v", names)
	}
}

// An image whose labels name a repo the run found agents in is an agent,
// linked to that repo, with no other sign.
func TestSync_LinksAnImageToTheRepoThatBuiltIt(t *testing.T) {
	reg := kubetest.NewRegistry("acme/web", map[string]string{"org.opencontainers.image.source": "https://github.com/acme-agents/web-agent"})
	defer reg.Close()
	f := kubetest.Sample()
	setImage(f, "web-", reg.Host()+"/acme/web@"+reg.Digest)
	s := kubetest.NewServer(f)
	defer s.Close()
	settings := explicit(t, s)
	settings["registries"] = "http://" + reg.Host()

	out := mustSync(t, settings, connectortest.View{Repos: []string{"github.com/acme-agents/web-agent"}})
	web := byWorkload(out)["deployment/web"]
	if web.Confidence != 90 || web.Evidence["source"] != "github.com/acme-agents/web-agent" || web.Fingerprint != "image:"+reg.Digest {
		t.Fatalf("web = %+v", web)
	}
	hasRepoKey := false
	for _, k := range web.Keys {
		hasRepoKey = hasRepoKey || k == "repo:github.com/acme-agents/web-agent"
	}
	if !hasRepoKey {
		t.Errorf("keys = %v, want the candidate repo", web.Keys)
	}

	// The same image from a repo the run found no agent in is not one.
	out = mustSync(t, settings, connectortest.View{Repos: []string{"github.com/acme-agents/other"}})
	if _, ok := byWorkload(out)["deployment/web"]; ok {
		t.Error("an image from a repo without agents is reported")
	}
}

// With nothing from phase 1, the agents the workloads declare or the keys they
// carry are still reported.
func TestSync_NoReposStillReportsDeclaredAgents(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	for name, view := range map[string]connector.RunView{"no view": nil, "empty view": connectortest.View{}} {
		out := mustSync(t, explicit(t, s), view)
		all := byWorkload(out)
		if len(out.Observations) != 3 || all["deployment/ticket-mcp"].Confidence != 100 {
			t.Errorf("%s: observations = %d", name, len(out.Observations))
		}
	}
}

// Every page is read, and the token is read from its file on every pass, since a
// projected token is replaced while the pass runs elsewhere.
func TestSync_PagesAndReadsTheTokenEachPass(t *testing.T) {
	f := kubetest.Sample()
	f.PageSize = 2
	s := kubetest.NewServer(f)
	defer s.Close()
	settings := explicit(t, s)
	out := mustSync(t, settings, nil)
	if len(out.Observations) != 3 {
		t.Fatalf("observations = %d", len(out.Observations))
	}

	const rotated = "rotated-token-value"
	if err := os.WriteFile(settings["token_file"], []byte(rotated), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := sync(t, settings, nil)
	if code := problemCode(t, err); code != connector.CodeCredentialRefused {
		t.Errorf("code = %s", code)
	}
	if strings.Contains(err.Error(), rotated) {
		t.Error("the token is in the error")
	}
}

// A service account that may not list jobs still lists pods: a cron job's pods
// are named by their job, and the gap says so.
func TestSync_JobsRefusedIsAGap(t *testing.T) {
	f := kubetest.Sample()
	f.RefuseJobs = true
	s := kubetest.NewServer(f)
	defer s.Close()
	out := mustSync(t, explicit(t, s), nil)
	if !hasGap(out, kubernetes.GapCronJobsUnnamed) {
		t.Errorf("gaps = %v", gapNames(out))
	}
	if _, ok := byWorkload(out)["job/nightly-summarizer-29901250"]; !ok {
		t.Error("the cron job's pod is not named by its job")
	}
}

func TestSync_RefusesBadSettings(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	base := explicit(t, s)
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for kk, vv := range base {
			m[kk] = vv
		}
		if v == "" {
			delete(m, k)
		} else {
			m[k] = v
		}
		return m
	}
	for name, settings := range map[string]map[string]string{
		"a name that does not fit": with("name", "Prod Cluster"),
		"no api_url":               with("api_url", ""),
		"no token_file":            with("token_file", ""),
		"a missing token file":     with("token_file", base["token_file"]+".missing"),
		"a missing ca file":        with("ca_file", base["ca_file"]+".missing"),
		"a ca file with no cert":   with("ca_file", kubetest.File(t, "ca.crt", []byte("not a certificate"))),
		"an empty token":           with("token_file", kubetest.File(t, "token", []byte("  \n"))),
		"a token with a space":     with("token_file", kubetest.File(t, "token", []byte("two words"))),
		"a context alone":          with("context", "lab"),
		"a bad registry":           with("registries", "http://%zz"),
		"a registry with a path":   with("registries", "ghcr.io/acme"),
		"an address with no https": with("api_url", "k8s.corp.test:6443"),
		"an address with a query":  with("api_url", s.URL+"?a=1"),
	} {
		_, err := sync(t, settings, nil)
		if code := problemCode(t, err); code != connector.CodeNotConnected {
			t.Errorf("%s: code = %s", name, code)
		}
	}
	// A plain http API address is refused where plain HTTP is not allowed.
	in := connectortest.Input(base, nil)
	in.Client = connector.NewClient(connector.ClientOptions{})
	in.Settings = with("api_url", strings.Replace(s.URL, "https://", "http://", 1))
	_, err := syncInput(t, in)
	if code := problemCode(t, err); code != connector.CodeNotConnected {
		t.Errorf("plain http: code = %s", code)
	}
}

// The name falls back to the API host when none is given.
func TestSync_NameDefaultsToTheAPIHost(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	settings := explicit(t, s)
	delete(settings, "name")
	out := mustSync(t, settings, nil)
	if len(out.Observations) == 0 || !strings.HasPrefix(out.Observations[0].Source, "cluster:127.0.0.1") {
		t.Errorf("source = %q", out.Observations[0].Source)
	}
}

func runner(log *slog.Logger) *connector.Runner {
	return &connector.Runner{Client: connectortest.Options(), Now: func() time.Time { return connectortest.Now }, Log: log}
}

func TestRunner_ReadsTheCluster(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	results, err := runner(nil).Run(context.Background(), []connector.Job{{
		Connector: kubernetes.New(),
		Settings:  explicit(t, s),
	}})
	if err != nil || len(results) != 1 {
		t.Fatalf("run = %d results, %v", len(results), err)
	}
	res := results[0]
	if res.Status != connector.StatusUsed || res.Output == nil || len(res.Output.Observations) != 3 {
		t.Fatalf("status = %s, problem = %v, output = %+v", res.Status, res.Problem, res.Output)
	}
	connectortest.Check(t, kubernetes.New().Info(), res.Output)
	eps := res.Interactions.Endpoints()
	if len(eps) != 2 {
		t.Errorf("endpoints = %+v", eps)
	}
}

// A refused token ends the pass failed, and the token reaches neither the
// problem nor the log.
func TestRunner_RefusedTokenFailsWithoutLeakingIt(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	const token = "not-the-token-12345"
	settings := explicit(t, s)
	settings["token_file"] = kubetest.TokenFile(t, token)
	var logs bytes.Buffer
	r := runner(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	results, err := r.Run(context.Background(), []connector.Job{{Connector: kubernetes.New(), Settings: settings}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusFailed || res.Problem == nil || res.Problem.Code != connector.CodeCredentialRefused {
		t.Fatalf("status = %s, problem = %+v", res.Status, res.Problem)
	}
	if strings.Contains(res.Problem.Message, token) || strings.Contains(logs.String(), token) {
		t.Error("the token reached the problem or the log")
	}
}

// A healthy cluster with nothing in it is used, not failed.
func TestRunner_EmptyClusterIsUsed(t *testing.T) {
	s := kubetest.NewServer(kubetest.Fixture{Token: kubetest.SampleToken})
	defer s.Close()
	results, err := runner(nil).Run(context.Background(), []connector.Job{{Connector: kubernetes.New(), Settings: explicit(t, s)}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusUsed || res.Output == nil || res.Output.Read < 1 || len(res.Output.Observations) != 0 {
		t.Fatalf("status = %s, problem = %+v, output = %+v", res.Status, res.Problem, res.Output)
	}
	connectortest.Check(t, kubernetes.New().Info(), res.Output)
	found := false
	for _, g := range res.Gaps {
		found = found || (g.Name == workloads.GapUnsignedAgents && g.Reason == connector.CodeNotVisible)
	}
	if !found {
		t.Errorf("gaps = %+v, want the always-named gap", res.Gaps)
	}
}

// With a registry named, an image outside it is met: its labels are unread.
func TestSync_AnImageOutsideTheNamedRegistriesIsAGap(t *testing.T) {
	reg := kubetest.NewRegistry("acme/web", map[string]string{})
	defer reg.Close()
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	settings := explicit(t, s)
	settings["registries"] = "http://" + reg.Host()
	out := mustSync(t, settings, nil)
	if !hasGap(out, workloads.GapImageLabelsUnread) {
		t.Errorf("gaps = %v", gapNames(out))
	}
}

// setLocal gives every pod of a workload an image loaded onto the node: id is
// its image id as the runtime writes it, and image the runtime's name for it.
func setLocal(f kubetest.Fixture, podPrefix, image, id string) {
	for _, p := range f.Pods {
		if strings.HasPrefix(p["metadata"].(map[string]any)["name"].(string), podPrefix) {
			for _, cs := range p["status"].(map[string]any)["containerStatuses"].([]any) {
				cs.(map[string]any)["image"] = image
				cs.(map[string]any)["imageID"] = id
			}
		}
	}
}

// An image loaded onto the node rather than pulled (kind, minikube, an
// air-gapped import) has a bare digest for its id: sha256:... under
// containerd, docker://sha256:... under cri-dockerd. Its agent is named by
// that id, and the image by the runtime's name for it, else the pod's.
func TestSync_AnImageLoadedOnTheNodeIsNamedByItsID(t *testing.T) {
	agentID := "sha256:" + strings.Repeat("1f", 32)
	mcpID := "sha256:" + strings.Repeat("2e", 32)
	f := kubetest.Sample()
	setLocal(f, "support-agent", agentID, agentID)
	setLocal(f, "ticket-mcp", "busybox:1.37.0", "docker://"+mcpID)
	s := kubetest.NewServer(f)
	defer s.Close()
	out := mustSync(t, explicit(t, s), nil)

	if hasGap(out, workloads.GapImagesWithoutDigest) {
		t.Errorf("gaps = %v", gapNames(out))
	}
	all := byWorkload(out)
	// The runtime calls support-agent's image by its id, so the pod's spec names it.
	if a := all["deployment/support-agent"]; a.Fingerprint != "image:"+agentID || a.Evidence["image"] != "l11-registry:5000/support-agent@"+agentID || a.Confidence != 70 {
		t.Errorf("support-agent = %s, %v, %d", a.Fingerprint, a.Evidence["image"], a.Confidence)
	}
	if m := all["deployment/ticket-mcp"]; m.Fingerprint != "image:"+mcpID || m.Evidence["image"] != "docker.io/library/busybox@"+mcpID || m.AgentType != "mcp_server" {
		t.Errorf("ticket-mcp = %s, %v, %s", m.Fingerprint, m.Evidence["image"], m.AgentType)
	}
}

// A local image's digest is the node's id for it, which no registry serves:
// its labels are not read, even from a registry the pass names.
func TestSync_ALocalImagesLabelsAreNotRead(t *testing.T) {
	reg := kubetest.NewRegistry("acme/web", map[string]string{"org.opencontainers.image.source": "https://github.com/acme-agents/web-agent"})
	defer reg.Close()
	f := kubetest.Sample()
	setLocal(f, "web-", reg.Host()+"/acme/web:1", reg.Digest)
	s := kubetest.NewServer(f)
	defer s.Close()
	settings := explicit(t, s)
	settings["registries"] = "http://" + reg.Host()

	out := mustSync(t, settings, connectortest.View{Repos: []string{"github.com/acme-agents/web-agent"}})
	if web, ok := byWorkload(out)["deployment/web"]; ok {
		t.Errorf("web is linked through a local image's labels: %+v", web)
	}
	if !hasGap(out, workloads.GapImageLabelsUnread) {
		t.Errorf("gaps = %v", gapNames(out))
	}
}

// A container that has not started has no image id to name an agent by: its
// pod is not scheduled, or it waits, such as for an image that cannot be
// pulled. One that shows a sign of an agent is named as a gap, and one with no
// sign is not, unless registries are named: then its image's labels are unread.
func TestSync_AContainerNotYetStarted(t *testing.T) {
	waiting := []any{map[string]any{"name": "agent", "image": "ghcr.io/acme/agent:2", "imageID": "",
		"state": map[string]any{"waiting": map[string]any{"reason": "ImagePullBackOff"}}}}
	unreadable := []any{map[string]any{"name": "agent", "image": "ghcr.io/acme/agent:2", "imageID": "an-id-without-a-digest"}}
	port := []any{map[string]any{"name": "PORT"}}
	for _, tc := range []struct {
		name        string
		annotations map[string]any
		env         []any
		statuses    []any
		registries  string
		gap         string
	}{
		{"not scheduled, annotated", map[string]any{"trustabl.ai/agent": "true"}, nil, nil, "", workloads.GapImagesWithoutDigest},
		{"not scheduled, a provider's key", nil, []any{map[string]any{"name": "OPENAI_API_KEY"}}, nil, "", workloads.GapImagesWithoutDigest},
		{"not scheduled, no sign", nil, port, nil, "", ""},
		{"not scheduled, no sign, registries named", nil, port, nil, "ghcr.io", workloads.GapImageLabelsUnread},
		{"waiting, annotated", map[string]any{"trustabl.ai/agent": "true"}, nil, waiting, "", workloads.GapImagesWithoutDigest},
		{"waiting, a provider's key", nil, []any{map[string]any{"name": "OPENAI_API_KEY"}}, waiting, "", workloads.GapImagesWithoutDigest},
		{"waiting, no sign", nil, port, waiting, "", ""},
		{"waiting, no sign, registries named", nil, port, waiting, "ghcr.io", workloads.GapImageLabelsUnread},
		{"started, an id without a digest", nil, port, unreadable, "", workloads.GapImagesWithoutDigest},
	} {
		f := kubetest.Sample()
		meta := map[string]any{"name": "waiting-agent", "namespace": "agents"}
		if tc.annotations != nil {
			meta["annotations"] = tc.annotations
		}
		status := map[string]any{"phase": "Pending"}
		if tc.statuses != nil {
			status["containerStatuses"] = tc.statuses
		}
		pod := map[string]any{
			"metadata": meta,
			"spec":     map[string]any{"containers": []any{map[string]any{"name": "agent", "image": "ghcr.io/acme/agent:2", "env": tc.env}}},
			"status":   status,
		}
		f.Pods = append(f.Pods, pod)
		if tc.registries != "" {
			f.Pods = []map[string]any{pod} // the sample's images are in other registries
		}
		s := kubetest.NewServer(f)
		settings := explicit(t, s)
		settings["registries"] = tc.registries
		out := mustSync(t, settings, nil)
		s.Close()
		for _, g := range []string{workloads.GapImagesWithoutDigest, workloads.GapImageLabelsUnread} {
			if got := hasGap(out, g); got != (g == tc.gap) {
				t.Errorf("%s: %s = %v, want the gap %q (gaps %v)", tc.name, g, got, tc.gap, gapNames(out))
			}
		}
		if want := len(f.Pods) - len(kubetest.Sample().Pods); want == 1 && len(out.Observations) != 3 || want < 1 && len(out.Observations) != 0 {
			t.Errorf("%s: observations = %d", tc.name, len(out.Observations))
		}
	}
}

// A server that keeps giving the same continue token ends the listing as the
// page cap does: incomplete, with the limit_reached reason.
func TestSync_ARepeatedContinueTokenEndsTheListing(t *testing.T) {
	f := kubetest.Sample()
	f.PageSize = 2
	f.RepeatContinue = true
	s := kubetest.NewServer(f)
	defer s.Close()
	out := mustSync(t, explicit(t, s), nil)
	found := false
	for _, g := range out.Gaps {
		found = found || g.Name == kubernetes.GapPods && g.Reason == connector.CodeLimitReached
	}
	if !found {
		t.Errorf("gaps = %+v, want %s with %s", out.Gaps, kubernetes.GapPods, connector.CodeLimitReached)
	}
}

// A token file that is a directory (not a regular file) is refused before it is
// opened.
func TestSync_ANonRegularTokenFileIsRefused(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	settings := explicit(t, s)
	settings["token_file"] = t.TempDir()
	_, err := sync(t, settings, nil)
	if err == nil {
		t.Fatal("a directory was taken as a token file")
	}
	if code := problemCode(t, err); code != connector.CodeNotConnected {
		t.Errorf("code = %s", code)
	}
}
