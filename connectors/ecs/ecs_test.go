package ecs_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/ecs"
	"github.com/trustabl/shadow-ai/connectors/ecs/ecstest"
	"github.com/trustabl/shadow-ai/connectors/internal/awsread/awsreadtest"
	"github.com/trustabl/shadow-ai/connectors/internal/workloads"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/schema"
)

// badKeyID is a key id the fake does not know. A different id, not only a
// different secret, keeps the signer in the client from reusing a key it derived
// for the good one.
const badKeyID = "AKIAWRONGKEY0000000A"

func key() map[string]string {
	return map[string]string{"access_key_id": ecstest.SampleAccessKeyID, "secret_access_key": ecstest.SampleSecretAccessKey}
}

func settings() map[string]string { return map[string]string{"regions": ecstest.SampleRegion} }

func input(s *ecstest.Server, set, cred map[string]string, run connector.RunView) connector.Input {
	in := connectortest.Input(set, cred)
	in.Endpoints = map[string]string{"ecs": s.URL}
	if run != nil {
		in.Run = run
	}
	return in
}

func syncWith(t *testing.T, s *ecstest.Server, set map[string]string, run connector.RunView) *connector.Output {
	t.Helper()
	got, err := ecs.New().Sync(context.Background(), input(s, set, key(), run))
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	connectortest.Check(t, ecs.New().Info(), got)
	return got
}

func byWorkload(got *connector.Output) map[string]schema.Observation {
	out := map[string]schema.Observation{}
	for _, o := range got.Observations {
		out[o.Evidence["workload"].(string)] = o
	}
	return out
}

func gapNames(got *connector.Output) []string {
	var out []string
	for _, g := range got.Gaps {
		out = append(out, g.Name)
	}
	slices.Sort(out)
	return out
}

func TestInfo_IsValid(t *testing.T) {
	info := ecs.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.ID != ecs.ID || !slices.Equal(info.Gaps, []string{workloads.GapUnsignedAgents}) || !slices.Equal(info.Needs, []string{connector.NeedRepos}) {
		t.Fatalf("info = %+v", info)
	}
	// It reads what runs, not what an agent touches, so it claims found alone.
	if !slices.Equal(info.Roles, []connector.Role{connector.RoleFound}) {
		t.Errorf("roles %v", info.Roles)
	}
	if field, why := connector.CheckSettings(info.Spec, map[string]string{"regions": "us-east-1,eu-west-1", "registries": "ghcr.io"}, nil); why != "" {
		t.Fatalf("spec refuses a good input: %s %s", field, why)
	}
	if _, why := connector.CheckSettings(info.Spec, map[string]string{"regions": "east"}, nil); why == "" {
		t.Error("spec takes a bad region")
	}
	if field, _ := connector.CheckSettings(info.Spec, map[string]string{"regions": "us-east-1", "registries": "ghcr.io,ghcr.io/acme"}, nil); field != "settings.registries" {
		t.Error("spec takes a registry with a path, which a pass refuses")
	}
}

func TestDetect_ReadsTheAWSVariables(t *testing.T) {
	env := connectortest.FakeEnv{Vars: map[string]string{
		"AWS_ACCESS_KEY_ID": ecstest.SampleAccessKeyID, "AWS_SECRET_ACCESS_KEY": ecstest.SampleSecretAccessKey, "AWS_REGION": "eu-west-1",
	}}.Env()
	got, err := ecs.New().Detect(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Detected || got.From != "AWS_ACCESS_KEY_ID" || got.Settings["regions"] != "eu-west-1" || got.Credential["access_key_id"] != ecstest.SampleAccessKeyID {
		t.Fatalf("Detect = %+v", got)
	}
	got, err = ecs.New().Detect(context.Background(), connectortest.FakeEnv{}.Env())
	if err != nil || got.Detected || got.Credential != nil {
		t.Fatalf("Detect with nothing = %+v, %v", got, err)
	}
}

// Each agent among a cluster's running tasks is an observation by its image's
// digest. A service's tasks are one sighting, a secret named for a model
// provider's key makes an agent without its value being read, an owner's label
// makes one, a task with no sign is not reported, and a task still pulling its
// image is a gap.
func TestSync_ReportsTheRunningAgents(t *testing.T) {
	s := ecstest.NewServer(ecstest.Sample())
	defer s.Close()
	got := syncWith(t, s, settings(), nil)

	all := byWorkload(got)
	if len(got.Observations) != 2 {
		t.Fatalf("observations = %d, want 2", len(got.Observations))
	}
	agent := all["service/support-agent"]
	if agent.Fingerprint != "image:"+ecstest.SampleAgentDigest || agent.Name != "support-agent" || agent.Confidence != 70 ||
		agent.Source != "aws-ecs:"+ecstest.SampleAccount+"/us-east-1" || agent.Role != schema.RoleFound || agent.Layer != 2 {
		t.Errorf("agent = %+v", agent)
	}
	if !slices.Equal(agent.Keys, []string{"image:" + ecstest.SampleAgentDigest, "resource:aws-ecs:" + ecstest.SampleAccount + "/us-east-1/agents/service/support-agent/agent"}) {
		t.Errorf("keys = %v", agent.Keys)
	}
	want := schema.Evidence{"kind": "workload", "workload": "service/support-agent", "cluster": "agents",
		"image": ecstest.SampleAgentImage + "@" + ecstest.SampleAgentDigest}
	if len(agent.Evidence) != len(want) {
		t.Errorf("evidence = %v", agent.Evidence)
	}
	for k, v := range want {
		if agent.Evidence[k] != v {
			t.Errorf("evidence[%s] = %v, want %v", k, agent.Evidence[k], v)
		}
	}
	if all["task/batch-summarizer"].Confidence != 100 {
		t.Errorf("batch confidence = %d", all["task/batch-summarizer"].Confidence)
	}
	if _, ok := all["service/web"]; ok {
		t.Error("a task with no sign was reported")
	}
	// No registry is named, so no label is read and none is unread.
	if g := gapNames(got); !slices.Equal(g, []string{workloads.GapImagesWithoutDigest}) {
		t.Errorf("gaps = %v", g)
	}
	if s.Calls["DescribeTaskDefinition"] != 3 {
		t.Errorf("definitions read = %d, want each once a pass (3)", s.Calls["DescribeTaskDefinition"])
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "never-read") {
		t.Error("a secret's reference reached the output")
	}
}

// webOverrides gives each web task of the sample the override, and adds a web
// task ahead of it that was given none.
func webOverrides(f ecstest.Fixture, override map[string]any) {
	tasks := f.Regions[ecstest.SampleRegion].Clusters[ecstest.SampleCluster]
	for i, task := range tasks {
		if task["group"] != "service:web" {
			continue
		}
		plain := map[string]any{}
		for k, v := range task {
			plain[k] = v
		}
		plain["taskArn"] = task["taskArn"].(string) + "0"
		task["overrides"] = map[string]any{"containerOverrides": []any{override}}
		f.Regions[ecstest.SampleRegion].Clusters[ecstest.SampleCluster] = slices.Insert(tasks, i, plain)
		return
	}
}

// A provider's key that a task was given when it started makes its container an
// agent, though the definition names none and another task of the service has no
// override. The key's value is never read.
func TestSync_AKeyInATasksOverrideMakesAnAgent(t *testing.T) {
	f := ecstest.Sample()
	webOverrides(f, map[string]any{"name": "web",
		"environment": []any{map[string]any{"name": "OPENAI_API_KEY", "value": "sk-never-read"}}})
	s := ecstest.NewServer(f)
	defer s.Close()
	got := syncWith(t, s, settings(), nil)
	if web := byWorkload(got)["service/web"]; len(got.Observations) != 3 || web.Confidence != 70 {
		t.Errorf("observations = %d, web = %+v", len(got.Observations), web)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "never-read") {
		t.Error("an override's value reached the output")
	}

	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	results, err := runner(log, s).Run(context.Background(), job(key()))
	if err != nil || len(results) != 1 {
		t.Fatalf("run = %d results, %v", len(results), err)
	}
	if strings.Contains(logs.String(), "never-read") {
		t.Error("an override's value reached the log")
	}
}

// An override's value is not decoded, whatever its kind, so one that is no
// string does not stop the read.
func TestSync_AnOverridesValueIsNotDecoded(t *testing.T) {
	f := ecstest.Sample()
	webOverrides(f, map[string]any{"name": "web",
		"environment": []any{map[string]any{"name": "OPENAI_API_KEY", "value": map[string]any{"odd": "never-read"}}}})
	s := ecstest.NewServer(f)
	defer s.Close()
	got := syncWith(t, s, settings(), nil)
	if _, ok := byWorkload(got)["service/web"]; !ok {
		t.Errorf("gaps = %+v, observations = %d: the value was decoded", got.Gaps, len(got.Observations))
	}
}

// An override counts for the container it names and no other.
func TestSync_AnOverrideOfAnotherContainerIsNoSign(t *testing.T) {
	f := ecstest.Sample()
	webOverrides(f, map[string]any{"name": "log-router",
		"environment": []any{map[string]any{"name": "OPENAI_API_KEY", "value": "sk-never-read"}}})
	s := ecstest.NewServer(f)
	defer s.Close()
	got := syncWith(t, s, settings(), nil)
	if _, ok := byWorkload(got)["service/web"]; ok || len(got.Observations) != 2 {
		t.Errorf("observations = %d, web reported = %v", len(got.Observations), ok)
	}
}

// A container that has not started has no digest to name an agent by. One that
// shows a sign of an agent is named as a gap, and one with no sign is not, unless
// registries are named: then its image's labels are unread. One that runs and has
// no digest always is a gap.
func TestSync_ContainerWithoutADigest(t *testing.T) {
	label := map[string]any{"dockerLabels": map[string]any{"trustabl.ai/agent": "true"}}
	key := map[string]any{"secrets": []any{map[string]any{"name": "OPENAI_API_KEY"}}}
	for _, tc := range []struct {
		name, status, registries string
		definition               map[string]any
		gap                      []string
	}{
		{"starting, labelled", "PENDING", "", label, []string{workloads.GapImagesWithoutDigest}},
		{"starting, a provider's key", "PENDING", "", key, []string{workloads.GapImagesWithoutDigest}},
		{"starting, no sign", "PENDING", "", map[string]any{}, nil},
		{"starting, no sign, registries named", "PENDING", "ghcr.io", map[string]any{}, []string{workloads.GapImageLabelsUnread}},
		{"running, no sign", "RUNNING", "", map[string]any{}, []string{workloads.GapImagesWithoutDigest}},
		{"no status, no sign", "", "", map[string]any{}, []string{workloads.GapImagesWithoutDigest}},
	} {
		f := ecstest.Sample()
		r := f.Regions[ecstest.SampleRegion]
		def := "arn:aws:ecs:us-east-1:" + ecstest.SampleAccount + ":task-definition/late:1"
		tc.definition["name"] = "late"
		r.Definitions[def] = map[string]any{"family": "late", "revision": 1, "containerDefinitions": []any{tc.definition}}
		container := map[string]any{"name": "late", "image": "ghcr.io/acme/late:1"}
		if tc.status != "" {
			container["lastStatus"] = tc.status
		}
		r.Clusters[ecstest.SampleCluster] = []map[string]any{{
			"taskArn": "arn:aws:ecs:us-east-1:" + ecstest.SampleAccount + ":task/agents/5a1b2c3d4e5f60718293a4b5c6d7e8f9", "clusterArn": ecstest.SampleCluster,
			"group": "service:late", "taskDefinitionArn": def, "desiredStatus": "RUNNING", "containers": []map[string]any{container}}}
		s := ecstest.NewServer(f)
		set := settings()
		set["registries"] = tc.registries
		got := syncWith(t, s, set, nil)
		s.Close()
		if gaps := gapNames(got); !slices.Equal(gaps, tc.gap) || len(got.Observations) != 0 {
			t.Errorf("%s: gaps %v, want %v; %d agents", tc.name, gaps, tc.gap, len(got.Observations))
		}
	}
}

// AWS takes a cluster name of 255 characters and the report 128. The agent stays,
// and its cluster keeps one spelling.
func TestSync_ALongClusterName(t *testing.T) {
	f := ecstest.Sample()
	r := f.Regions[ecstest.SampleRegion]
	name := strings.Repeat("customer-support-platform-", 7) + "prod"
	r.Clusters = map[string][]map[string]any{"arn:aws:ecs:us-east-1:" + ecstest.SampleAccount + ":cluster/" + name: r.Clusters[ecstest.SampleCluster]}
	f.Regions[ecstest.SampleRegion] = r
	s := ecstest.NewServer(f)
	defer s.Close()
	got := syncWith(t, s, settings(), nil)
	connectortest.Check(t, ecs.New().Info(), got)
	if len(got.Observations) != 2 {
		t.Fatalf("observations = %d, want the sample's 2", len(got.Observations))
	}
	for _, o := range got.Observations {
		if c, _ := o.Evidence["cluster"].(string); len(c) != 128 || !strings.HasPrefix(c, "customer-support-platform-") {
			t.Errorf("cluster = %q", c)
		}
		if !slices.ContainsFunc(o.Keys, func(k string) bool { return strings.Contains(k, "/"+name+"/") }) {
			t.Errorf("no key holds the whole name: %v", o.Keys)
		}
	}
}

// Two containers of a task that run one image are two agents, and a container
// with no sign beside them is none.
func TestSync_ContainersThatShareAnImageAreTwoAgents(t *testing.T) {
	f := ecstest.Sample()
	r := f.Regions[ecstest.SampleRegion]
	def := "arn:aws:ecs:us-east-1:" + ecstest.SampleAccount + ":task-definition/crew:1"
	container := func(name string) map[string]any {
		return map[string]any{"name": name, "image": ecstest.SampleAgentImage + ":3", "imageDigest": ecstest.SampleAgentDigest, "lastStatus": "RUNNING"}
	}
	labels := map[string]any{"trustabl.ai/agent": "planner,writer"}
	r.Definitions[def] = map[string]any{"family": "crew", "revision": 1, "containerDefinitions": []any{
		map[string]any{"name": "planner", "dockerLabels": labels}, map[string]any{"name": "writer", "dockerLabels": labels},
		map[string]any{"name": "helper", "dockerLabels": labels}}}
	for _, id := range []string{"5a1b2c3d4e5f60718293a4b5c6d7e8f9", "6a1b2c3d4e5f60718293a4b5c6d7e8f9"} {
		r.Clusters[ecstest.SampleCluster] = append(r.Clusters[ecstest.SampleCluster], map[string]any{
			"taskArn": "arn:aws:ecs:us-east-1:" + ecstest.SampleAccount + ":task/agents/" + id, "clusterArn": ecstest.SampleCluster,
			"group": "service:crew", "taskDefinitionArn": def, "lastStatus": "RUNNING", "desiredStatus": "RUNNING",
			"containers": []map[string]any{container("writer"), container("helper"), container("planner")}})
	}
	s := ecstest.NewServer(f)
	defer s.Close()
	var keys, names []string
	for _, o := range syncWith(t, s, settings(), nil).Observations {
		if o.Evidence["workload"] == "service/crew" {
			keys, names = append(keys, o.Keys[1]), append(names, o.Name)
		}
	}
	crew := "resource:aws-ecs:" + ecstest.SampleAccount + "/us-east-1/agents/service/crew/"
	if !slices.Equal(keys, []string{crew + "planner", crew + "writer"}) {
		t.Errorf("keys = %v", keys)
	}
	if !slices.Equal(names, []string{"crew/planner", "crew/writer"}) {
		t.Errorf("names = %v", names)
	}
}

// An image the task definition pins by digest is still read by its digest.
func TestSync_APinnedImageKeepsItsDigest(t *testing.T) {
	f := ecstest.Sample()
	for _, task := range f.Regions[ecstest.SampleRegion].Clusters[ecstest.SampleCluster] {
		for _, c := range task["containers"].([]map[string]any) {
			if c["name"] == "summarizer" {
				c["image"] = "ghcr.io/acme/summarizer:1.4@" + ecstest.SampleBatchDigest
			}
		}
	}
	s := ecstest.NewServer(f)
	defer s.Close()
	got := syncWith(t, s, settings(), nil)
	if img := byWorkload(got)["task/batch-summarizer"].Evidence["image"]; img != "ghcr.io/acme/summarizer@"+ecstest.SampleBatchDigest {
		t.Errorf("image = %v", img)
	}
}

// A wrong secret is refused by the signature check, and the error does not
// repeat it.
func TestSync_SignsEveryRequest(t *testing.T) {
	s := ecstest.NewServer(ecstest.Sample())
	defer s.Close()
	cred := map[string]string{"access_key_id": badKeyID, "secret_access_key": "not-the-secret-access-key"}
	_, err := ecs.New().Sync(context.Background(), input(s, settings(), cred, nil))
	if err == nil {
		t.Fatal("a wrong secret was accepted")
	}
	if strings.Contains(err.Error(), "not-the-secret") || connector.ProblemOf(err).Code != connector.CodeCredentialRefused {
		t.Errorf("error = %v (%s)", err, connector.ProblemOf(err).Code)
	}
}

func TestSync_RefusesBadSettings(t *testing.T) {
	s := ecstest.NewServer(ecstest.Sample())
	defer s.Close()
	cases := map[string]struct{ set, cred map[string]string }{
		"no region":      {map[string]string{}, key()},
		"bad region":     {map[string]string{"regions": "east"}, key()},
		"half a key":     {settings(), map[string]string{"access_key_id": ecstest.SampleAccessKeyID}},
		"bad registries": {map[string]string{"regions": "us-east-1", "registries": "not a host!"}, key()},
	}
	for name, c := range cases {
		_, err := ecs.New().Sync(context.Background(), input(s, c.set, c.cred, nil))
		if err == nil || connector.ProblemOf(err).Code != connector.CodeNotConnected {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if s.Calls["ListClusters"] != 0 {
		t.Error("a refused setting still reached ECS")
	}
}

// Each region is read in turn, and an agent is named by its own region.
func TestSync_ReadsEveryRegion(t *testing.T) {
	f := ecstest.Sample()
	west := ecstest.Sample().Regions[ecstest.SampleRegion]
	f.Regions["eu-west-1"] = west
	s := ecstest.NewServer(f)
	defer s.Close()
	got := syncWith(t, s, map[string]string{"regions": "us-east-1, eu-west-1, us-east-1"}, nil)
	var sources []string
	for _, o := range got.Observations {
		sources = append(sources, o.Source)
	}
	slices.Sort(sources)
	if len(sources) != 4 || sources[0] != "aws-ecs:"+ecstest.SampleAccount+"/eu-west-1" || sources[3] != "aws-ecs:"+ecstest.SampleAccount+"/us-east-1" {
		t.Errorf("sources = %v", sources)
	}
}

// With no AWS key given, the default chain finds one in the environment, and
// STS is asked who it is before ECS is read.
func TestSync_DefaultChain(t *testing.T) {
	awsreadtest.Isolate(t)
	t.Setenv("AWS_ACCESS_KEY_ID", ecstest.SampleAccessKeyID)
	t.Setenv("AWS_SECRET_ACCESS_KEY", ecstest.SampleSecretAccessKey)
	s := ecstest.NewServer(ecstest.Sample())
	defer s.Close()
	sts := awsreadtest.NewSTS(t)
	in := input(s, settings(), nil, nil)
	in.Endpoints["sts"] = sts.URL
	got, err := ecs.New().Sync(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	connectortest.Check(t, ecs.New().Info(), got)
	if len(got.Observations) != 2 || sts.CallerIdentityCalls() != 1 {
		t.Errorf("observations = %d, caller identity calls = %d", len(got.Observations), sts.CallerIdentityCalls())
	}
}

func TestSync_DefaultChainWithNoCredential(t *testing.T) {
	awsreadtest.Isolate(t)
	s := ecstest.NewServer(ecstest.Sample())
	defer s.Close()
	_, err := ecs.New().Sync(context.Background(), input(s, settings(), nil, nil))
	if err == nil || connector.ProblemOf(err).Code != connector.CodeNotConnected {
		t.Fatalf("err = %v", err)
	}
	if s.Calls["ListClusters"] != 0 {
		t.Error("ECS was read with no credential")
	}
}

// An image's labels name the repo that built it. When the run found agents in
// that repo, the image is an agent, with the repo as a candidate key; with no
// view of the run, the same image is not reported.
func TestSync_ReadsReposFromPhaseOne(t *testing.T) {
	reg := newRegistry(t, map[string]string{"org.opencontainers.image.source": "https://github.com/acme/web"})
	defer reg.Close()
	f := ecstest.Sample()
	addWeb(f, reg)
	s := ecstest.NewServer(f)
	defer s.Close()
	set := settings()
	set["registries"] = "http://" + reg.host()

	got := syncWith(t, s, set, connectortest.View{Repos: []string{"github.com/acme/web"}})
	web, ok := byWorkload(got)["service/shop"]
	if !ok || len(got.Observations) != 3 {
		t.Fatalf("observations = %d, shop found = %v", len(got.Observations), ok)
	}
	if web.Confidence != 90 || web.Fingerprint != "image:"+reg.digest || web.Evidence["source"] != "github.com/acme/web" {
		t.Errorf("web = %+v", web)
	}
	if !slices.Equal(web.Keys, []string{"image:" + reg.digest, "repo:github.com/acme/web", "resource:aws-ecs:" + ecstest.SampleAccount + "/us-east-1/agents/service/shop/shop"}) {
		t.Errorf("keys = %v", web.Keys)
	}

	// The repo is not one with agents: not reported.
	got = syncWith(t, s, set, connectortest.View{Repos: []string{"github.com/acme/other"}})
	if _, ok := byWorkload(got)["service/shop"]; ok {
		t.Error("an image from a repo with no agents was reported")
	}
}

// With nothing from phase 1, declared and key-signed agents are still reported.
func TestSync_NoReposStillReportsDeclaredAgents(t *testing.T) {
	s := ecstest.NewServer(ecstest.Sample())
	defer s.Close()
	for name, run := range map[string]connector.RunView{"empty view": connectortest.View{}, "no view": nil} {
		in := input(s, settings(), key(), nil)
		in.Run = run
		got, err := ecs.New().Sync(context.Background(), in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		connectortest.Check(t, ecs.New().Info(), got)
		if len(got.Observations) != 2 {
			t.Errorf("%s: observations = %d, want 2", name, len(got.Observations))
		}
	}
}

func runner(log *slog.Logger, s *ecstest.Server) *connector.Runner {
	return &connector.Runner{
		Client: connectortest.Options(), Now: func() time.Time { return connectortest.Now }, Log: log,
		Endpoints: map[string]string{"ecs": s.URL},
	}
}

func job(cred map[string]string) []connector.Job {
	return []connector.Job{{Connector: ecs.New(), Settings: settings(), Credential: cred}}
}

func TestRunner_ReadsTheAccount(t *testing.T) {
	s := ecstest.NewServer(ecstest.Sample())
	defer s.Close()
	results, err := runner(nil, s).Run(context.Background(), job(key()))
	if err != nil || len(results) != 1 {
		t.Fatalf("run = %d results, %v", len(results), err)
	}
	res := results[0]
	if res.Phase != 2 || res.Status != connector.StatusPartial || res.Output == nil || len(res.Output.Observations) != 2 {
		t.Fatalf("phase = %d, status = %s, problem = %v, output = %+v", res.Phase, res.Status, res.Problem, res.Output)
	}
	connectortest.Check(t, ecs.New().Info(), res.Output)
}

func TestRunner_AnEmptyAccountIsUsed(t *testing.T) {
	s := ecstest.NewServer(ecstest.Fixture{AccessKeyID: ecstest.SampleAccessKeyID, SecretAccessKey: ecstest.SampleSecretAccessKey})
	defer s.Close()
	results, err := runner(nil, s).Run(context.Background(), job(key()))
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusUsed || res.Output == nil || res.Output.Read < 1 || len(res.Output.Observations) != 0 {
		t.Fatalf("status = %s, problem = %v, output = %+v", res.Status, res.Problem, res.Output)
	}
	connectortest.Check(t, ecs.New().Info(), res.Output)
}

// A key AWS refuses fails the pass, and neither the problem nor the log holds
// the key.
func TestRunner_ARefusedKeyFailsWithoutEchoing(t *testing.T) {
	s := ecstest.NewServer(ecstest.Sample())
	defer s.Close()
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	const secret = "not-the-secret-access-key-12345"
	results, err := runner(log, s).Run(context.Background(), job(map[string]string{"access_key_id": badKeyID, "secret_access_key": secret}))
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusFailed || res.Problem == nil || res.Problem.Code != connector.CodeCredentialRefused {
		t.Fatalf("status = %s, problem = %+v", res.Status, res.Problem)
	}
	if strings.Contains(res.Problem.Message, secret) || strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), badKeyID) {
		t.Error("the key reached the problem or the log")
	}
}

// registry is a stand-in for an image registry that serves one image's labels.
type registry struct {
	*httptest.Server
	digest string
	blobs  map[string][]byte
}

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func newRegistry(t *testing.T, labels map[string]string) *registry {
	t.Helper()
	config, err := json.Marshal(map[string]any{"architecture": "amd64", "config": map[string]any{"Labels": labels}})
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(map[string]any{"mediaType": "application/vnd.oci.image.manifest.v1+json", "config": map[string]any{"digest": digestOf(config)}})
	if err != nil {
		t.Fatal(err)
	}
	r := &registry{digest: digestOf(manifest), blobs: map[string][]byte{digestOf(config): config, digestOf(manifest): manifest}}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		digest := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
		body, ok := r.blobs[digest]
		if !ok || !strings.HasPrefix(req.URL.Path, "/v2/team/web/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	}))
	return r
}

func (r *registry) host() string { return strings.TrimPrefix(r.URL, "http://") }

// addWeb adds a service whose image the registry holds and whose definition has
// no sign of its own.
func addWeb(f ecstest.Fixture, reg *registry) {
	region := f.Regions[ecstest.SampleRegion]
	def := "arn:aws:ecs:us-east-1:" + ecstest.SampleAccount + ":task-definition/shop:1"
	region.Clusters[ecstest.SampleCluster] = append(region.Clusters[ecstest.SampleCluster], map[string]any{
		"taskArn": "arn:aws:ecs:us-east-1:" + ecstest.SampleAccount + ":task/agents/5a1b2c3d4e5f60718293a4b5c6d7e8f9",
		"group":   "service:shop", "taskDefinitionArn": def, "desiredStatus": "RUNNING",
		"containers": []map[string]any{{"name": "shop", "image": reg.host() + "/team/web:2", "imageDigest": reg.digest}},
	})
	region.Definitions[def] = map[string]any{"family": "shop", "containerDefinitions": []any{map[string]any{"name": "shop"}}}
}

// With a registry named, an image outside it is met: its labels are unread.
func TestSync_AnImageOutsideTheNamedRegistriesIsAGap(t *testing.T) {
	reg := newRegistry(t, map[string]string{})
	defer reg.Close()
	s := ecstest.NewServer(ecstest.Sample())
	defer s.Close()
	set := settings()
	set["registries"] = "http://" + reg.host()
	got := syncWith(t, s, set, nil)
	if g := gapNames(got); !slices.Equal(g, []string{workloads.GapImageLabelsUnread, workloads.GapImagesWithoutDigest}) {
		t.Errorf("gaps = %v", g)
	}
}

// A role that may not describe task definitions loses the signs a definition
// holds. The pass says so, and is not clean.
func TestSync_RefusedDefinitionsAreAGap(t *testing.T) {
	f := ecstest.Sample()
	f.RefuseDefinitions = true
	s := ecstest.NewServer(f)
	defer s.Close()
	got := syncWith(t, s, settings(), nil)
	var reason string
	for _, g := range got.Gaps {
		if g.Name == ecs.GapClusters {
			reason = g.Reason
		}
	}
	if reason != connector.CodeMissingPermission {
		t.Errorf("gaps = %+v, want %s with %s", got.Gaps, ecs.GapClusters, connector.CodeMissingPermission)
	}
	if len(got.Observations) != 0 {
		t.Errorf("observations = %d, want none without definitions", len(got.Observations))
	}
	// The refusal is not cached as an empty definition: each task asks again.
	if s.Calls["DescribeTaskDefinition"] < 3 {
		t.Errorf("definitions asked = %d, want every one asked", s.Calls["DescribeTaskDefinition"])
	}
}

func TestSync_AnUnrecognisedClusterIsAGap(t *testing.T) {
	f := ecstest.Sample()
	r := f.Regions[ecstest.SampleRegion]
	r.Clusters["arn:aws:ecs:us-east-1:12:cluster/odd"] = nil
	s := ecstest.NewServer(f)
	defer s.Close()
	got := syncWith(t, s, settings(), nil)
	found := false
	for _, g := range got.Gaps {
		found = found || g.Name == ecs.GapUnrecognisedResources && g.Reason == connector.CodePartial
	}
	if !found || len(got.Observations) != 2 {
		t.Errorf("gaps = %+v, observations = %d", got.Gaps, len(got.Observations))
	}
}

// A server that returns the same nextToken forever ends the listing as the page
// cap does: incomplete, with the limit_reached reason.
func TestSync_ARepeatedTokenEndsTheListing(t *testing.T) {
	f := ecstest.Sample()
	f.RepeatToken = true
	s := ecstest.NewServer(f)
	defer s.Close()
	got := syncWith(t, s, settings(), nil)
	found := false
	for _, g := range got.Gaps {
		found = found || g.Name == ecs.GapRegions && g.Reason == connector.CodeLimitReached
	}
	if !found {
		t.Errorf("gaps = %+v, want %s with %s", got.Gaps, ecs.GapRegions, connector.CodeLimitReached)
	}
	if n := s.Calls["ListClusters"]; n > 3 {
		t.Errorf("ListClusters calls = %d, the repeat was not noticed", n)
	}
}

// The whole path with a role and no key anywhere: the source is set up with
// its regions alone, detection connects it, and the run signs its reads with
// what the role's address gives. It is the same with roles only.
func TestRole_FromDetectionToTheReads(t *testing.T) {
	for name, newConnector := range map[string]func() *ecs.Connector{"default chain": ecs.New, "roles only": ecs.NewRolesOnly} {
		t.Run(name, func(t *testing.T) {
			awsreadtest.Isolate(t)
			sts := awsreadtest.NewSTS(t)
			s := ecstest.NewServer(ecstest.Sample())
			defer s.Close()
			role := awsreadtest.NewRoleEndpoint(t, ecstest.SampleAccessKeyID, ecstest.SampleSecretAccessKey)
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", role)

			reg, err := connector.NewRegistry(newConnector())
			if err != nil {
				t.Fatal(err)
			}
			plan, err := detect.Survey(context.Background(), detect.Options{Registry: reg, Yes: true, Machine: detecttest.Machine{GOOS: "linux", Vars: map[string]string{
				detect.VarName(ecs.ID, "regions"): ecstest.SampleRegion, "AWS_CONTAINER_CREDENTIALS_FULL_URI": role,
			}}.Machine()})
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			r := connector.Runner{
				Client: connectortest.Options(), Now: func() time.Time { return connectortest.Now },
				Endpoints: map[string]string{"sts": sts.URL, "ecs": s.URL},
				Log:       slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
			}
			results, err := r.Run(context.Background(), plan.Jobs())
			if err != nil || len(results) != 1 {
				t.Fatalf("%d results, %v; the source is %q (%s)", len(results), err, plan.Sources[0].Status, plan.Sources[0].Why)
			}
			res := results[0]
			if res.Output == nil || len(res.Output.Observations) != 2 || sts.CallerIdentityCalls() != 1 {
				t.Fatalf("status = %s, problem = %v, caller identity calls = %d", res.Status, res.Problem, sts.CallerIdentityCalls())
			}
			for _, v := range []string{ecstest.SampleAccessKeyID, ecstest.SampleSecretAccessKey, "role-token", role} {
				if strings.Contains(logs.String(), v) {
					t.Error("the log holds a part of the credential, or where it came from")
				}
			}
		})
	}
}

// With roles only, the connector takes no key and no profile, and says nothing
// of one but what it refuses.
func TestInfo_RolesOnly(t *testing.T) {
	info := ecs.NewRolesOnly().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if len(info.Spec.Credentials) != 0 || len(info.Spec.Refuses.Fields) == 0 || info.Spec.Ambient != "IAM role of this task, pod or instance" {
		t.Errorf("spec = %+v", info.Spec)
	}
	info.Spec.Refuses = connector.Refusal{}
	if w := regexp.MustCompile(`(?i)key|profile|secret|session_token|credential chain`).FindString(fmt.Sprintf("%+v", info)); w != "" {
		t.Errorf("it says %q: %+v", w, info)
	}
	av, err := ecs.NewRolesOnly().Detect(context.Background(), connectortest.FakeEnv{Vars: map[string]string{
		"AWS_ACCESS_KEY_ID": ecstest.SampleAccessKeyID, "AWS_SECRET_ACCESS_KEY": ecstest.SampleSecretAccessKey, "AWS_REGION": "eu-west-1",
	}}.Env())
	if err != nil || av.Detected || av.Credential != nil || av.Settings["regions"] != "eu-west-1" {
		t.Errorf("Detect = %+v, %v", av, err)
	}
}

// With roles only, a key reads nothing, in the input or in the environment.
func TestSync_RolesOnlyUsesNoKey(t *testing.T) {
	awsreadtest.Isolate(t)
	s := ecstest.NewServer(ecstest.Sample())
	defer s.Close()
	sts := awsreadtest.NewSTS(t)
	sync := func(cred map[string]string) error {
		in := input(s, settings(), cred, nil)
		in.Endpoints["sts"] = sts.URL
		_, err := ecs.NewRolesOnly().Sync(context.Background(), in)
		return err
	}
	given := sync(key())
	t.Setenv("AWS_ACCESS_KEY_ID", ecstest.SampleAccessKeyID)
	t.Setenv("AWS_SECRET_ACCESS_KEY", ecstest.SampleSecretAccessKey)
	for name, err := range map[string]error{"in the input": given, "in the environment": sync(nil)} {
		if err == nil || connector.ProblemOf(err).Code != connector.CodeNotConnected || !strings.Contains(err.Error(), "with an IAM role only") {
			t.Errorf("a key %s: %v", name, err)
		}
	}
	if sts.CallerIdentityCalls() != 0 || s.Calls["ListClusters"] != 0 {
		t.Error("the key was used")
	}
}
