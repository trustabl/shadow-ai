package agentcore_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/agentcore"
	act "github.com/trustabl/shadow-ai/connectors/agentcore/agentcoretest"
	"github.com/trustabl/shadow-ai/connectors/internal/awsread"
	"github.com/trustabl/shadow-ai/connectors/internal/awsread/awsreadtest"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/schema"
)

const arnPrefix = "arn:aws:bedrock-agentcore:us-east-1:" + act.SampleAccount + ":"

func keyCredential() map[string]string {
	return map[string]string{awsread.FieldAccessKeyID: act.SampleAccessKeyID, awsread.FieldSecretAccessKey: act.SampleSecretAccessKey}
}

func input(s *act.Server, cred map[string]string, regions ...string) connector.Input {
	if len(regions) == 0 {
		regions = []string{act.SampleRegion}
	}
	in := connectortest.Input(map[string]string{awsread.SettingRegions: strings.Join(regions, ",")}, cred)
	in.Endpoints = map[string]string{"agentcore": s.URL}
	return in
}

func sync(t *testing.T, in connector.Input) *connector.Output {
	t.Helper()
	out, err := agentcore.New().Sync(context.Background(), in)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	connectortest.Check(t, agentcore.New().Info(), out)
	return out
}

func byFingerprint(out *connector.Output) map[string]schema.Observation {
	m := map[string]schema.Observation{}
	for _, o := range out.Observations {
		m[o.Fingerprint] = o
	}
	return m
}

func list(v any) []string {
	l, _ := v.([]string)
	return l
}

func gapNames(out *connector.Output) []string {
	var names []string
	for _, g := range out.Gaps {
		names = append(names, g.Name)
	}
	return names
}

func hasGap(out *connector.Output, name string) bool { return slices.Contains(gapNames(out), name) }

func TestInfo_IsValid(t *testing.T) {
	info := agentcore.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.ID != "bedrock-agentcore" || !reflect.DeepEqual(info.Gaps, []string{agentcore.GapRuntimeTools, agentcore.GapUnlistedRegions}) {
		t.Errorf("info = %+v", info)
	}
	// The fake checks signatures against this constant, so the name AWS signs
	// AgentCore for is pinned here.
	if agentcore.SigningName != "bedrock-agentcore" {
		t.Errorf("SigningName = %q", agentcore.SigningName)
	}
}

// Each runtime and gateway is an observation with a platform fingerprint, its
// ARN. A runtime is a workload, or an MCP server when it serves MCP; a gateway
// is an MCP server whose targets are its tools, with what each reaches as a
// host, a function or an API, never a path or a query. A runtime that failed to
// come up is not reported, and a runtime's environment variables are never read.
func TestSync_ReadsRuntimesAndGateways(t *testing.T) {
	s := act.NewServer(act.Sample())
	defer s.Close()
	out := sync(t, input(s, keyCredential()))

	all := byFingerprint(out)
	if len(all) != 3 {
		t.Fatalf("observations = %d, want 3", len(all))
	}
	supportARN := arnPrefix + "runtime/" + act.SampleSupportAgent
	support := all["platform:bedrock-agentcore:"+supportARN]
	if support.Name != "support_agent" || support.AgentType != "workload" || support.Layer != 3 ||
		support.Evidence["agent_id"] != act.SampleSupportAgent || support.Evidence["environment"] != act.SampleAccount+":us-east-1" {
		t.Errorf("support = %+v", support)
	}
	if support.Role != schema.RoleFound || support.Person != "" {
		t.Errorf("role = %q, person = %q", support.Role, support.Person)
	}
	if got := all["platform:bedrock-agentcore:"+arnPrefix+"runtime/"+act.SampleTicketServer].AgentType; got != "mcp_server" {
		t.Errorf("ticket server type = %q", got)
	}

	gateway := all["platform:bedrock-agentcore:"+arnPrefix+"gateway/"+act.SampleGateway]
	if gateway.Name != "support-gateway" || gateway.AgentType != "mcp_server" {
		t.Errorf("gateway = %+v", gateway)
	}
	if got := list(gateway.Evidence["tools"]); !reflect.DeepEqual(got, []string{"orders-api", "refunds", "ticket-runtime", "tickets"}) {
		t.Errorf("tools = %v", got)
	}
	want := []string{"agentcore-runtime:" + act.SampleTicketServer, "lambda:refund-handler", "mcp:mcp.tickets.example.com", "openapi"}
	if got := list(gateway.Evidence["connectors"]); !reflect.DeepEqual(got, want) {
		t.Errorf("connectors = %v", got)
	}

	if s.Calls["GetAgentRuntime"] != 2 {
		t.Errorf("GetAgentRuntime = %d: the failed runtime is not read", s.Calls["GetAgentRuntime"])
	}
	if s.Calls["ListGatewayTargets"] < 2 {
		t.Errorf("ListGatewayTargets = %d: the targets came in pages", s.Calls["ListGatewayTargets"])
	}
	if len(out.Gaps) != 0 {
		t.Errorf("gaps = %v: the always-named gaps are Info's", out.Gaps)
	}
	if out.Read == 0 {
		t.Error("Read = 0")
	}

	raw := schemaJSON(t, out)
	for _, leak := range []string{"never-read", "tenant=acme"} {
		if strings.Contains(raw, leak) {
			t.Errorf("the output holds %q", leak)
		}
	}
}

func schemaJSON(t *testing.T, out *connector.Output) string {
	t.Helper()
	var b strings.Builder
	for _, o := range out.Observations {
		c, err := o.Canonical()
		if err != nil {
			t.Fatal(err)
		}
		b.Write(c)
	}
	return b.String()
}

// The ARN is a key, with the platform key; an image named by digest is a key
// too, and one named by a tag is not.
func TestSync_KeysAreTheARNAndTheImageDigest(t *testing.T) {
	digest := "sha256:" + strings.Repeat("ab", 32)
	f := act.Sample()
	region := f.Regions[act.SampleRegion]
	runtimes := make([]map[string]any, len(region.Runtimes))
	copy(runtimes, region.Runtimes)
	byDigest := map[string]any{}
	for k, v := range runtimes[0] {
		byDigest[k] = v
	}
	byDigest["agentRuntimeArtifact"] = map[string]any{"containerConfiguration": map[string]any{
		"containerUri": act.SampleAccount + ".dkr.ecr.us-east-1.amazonaws.com/support-agent@" + digest}}
	runtimes[0] = byDigest
	region.Runtimes = runtimes
	f.Regions[act.SampleRegion] = region
	s := act.NewServer(f)
	defer s.Close()

	out := sync(t, input(s, keyCredential()))
	all := byFingerprint(out)

	supportARN := arnPrefix + "runtime/" + act.SampleSupportAgent
	support := all["platform:bedrock-agentcore:"+supportARN]
	wantKeys := []string{"platform:bedrock-agentcore:" + supportARN, supportARN, "image:" + digest}
	if !reflect.DeepEqual(support.Keys, wantKeys) {
		t.Errorf("keys = %v, want %v", support.Keys, wantKeys)
	}
	ticket := all["platform:bedrock-agentcore:"+arnPrefix+"runtime/"+act.SampleTicketServer]
	if len(ticket.Keys) != 2 || ticket.Keys[1] != arnPrefix+"runtime/"+act.SampleTicketServer {
		t.Errorf("ticket keys = %v", ticket.Keys)
	}
	for _, o := range out.Observations {
		for _, k := range o.Keys {
			if _, ok := schema.ParseKey(k); !ok {
				t.Errorf("key %q does not parse", k)
			}
		}
	}
}

func TestSync_ObservationsCarryNoOwner(t *testing.T) {
	s := act.NewServer(act.Sample())
	defer s.Close()
	out := sync(t, input(s, keyCredential()))
	for _, o := range out.Observations {
		if o.Person != "" || o.Role != schema.RoleFound {
			t.Errorf("%s: person %q, role %q", o.Name, o.Person, o.Role)
		}
		if !slices.ContainsFunc(o.Keys, func(k string) bool { return strings.HasPrefix(k, "arn:aws:bedrock-agentcore:") }) {
			t.Errorf("%s: no ARN key in %v", o.Name, o.Keys)
		}
	}
}

// Every request is signed for bedrock-agentcore in its region with the key
// given: the fake signs each again and refuses a mismatch, as AWS does.
func TestSync_SignsEveryRequest(t *testing.T) {
	s := act.NewServer(act.Sample())
	defer s.Close()
	cred := keyCredential()
	// A key the fake does not hold. (A wrong secret under the fake's own key id
	// would not do: the shared signer caches derived keys by key id.)
	const wrong = "AKIAWRONGKEY00000001"
	cred[awsread.FieldAccessKeyID] = wrong
	_, err := agentcore.New().Sync(context.Background(), input(s, cred))
	if p := connector.ProblemOf(err); err == nil || p.Code != connector.CodeCredentialRefused {
		t.Fatalf("err = %v, problem = %+v", err, p)
	}
	if strings.Contains(err.Error(), wrong) {
		t.Error("the error holds the secret")
	}
}

// Each region named is read, once. A region that cannot be read is a gap, in
// either order; when none can be read the pass fails.
func TestSync_ReadsEveryRegionNamed(t *testing.T) {
	f := act.Sample()
	f.Regions["eu-west-1"] = act.Region{Gateways: []map[string]any{{
		"gatewayArn": "arn:aws:bedrock-agentcore:eu-west-1:" + act.SampleAccount + ":gateway/eu-gateway-f6g7h8i9j0",
		"gatewayId":  "eu-gateway-f6g7h8i9j0", "name": "eu-gateway", "status": "READY", "protocolType": "MCP",
	}}}
	s := act.NewServer(f)
	defer s.Close()
	out := sync(t, input(s, keyCredential(), "us-east-1", "eu-west-1", "us-east-1"))
	eu := byFingerprint(out)["platform:bedrock-agentcore:arn:aws:bedrock-agentcore:eu-west-1:"+act.SampleAccount+":gateway/eu-gateway-f6g7h8i9j0"]
	if eu.Evidence["environment"] != act.SampleAccount+":eu-west-1" {
		t.Errorf("eu = %+v", eu)
	}
	if len(out.Observations) != 4 {
		t.Errorf("observations = %d, want 4: a region named twice is read once", len(out.Observations))
	}

	f.Refuse = map[string]bool{"eu-west-1": true}
	s2 := act.NewServer(f)
	defer s2.Close()
	out = sync(t, input(s2, keyCredential(), "us-east-1", "eu-west-1"))
	if len(out.Observations) != 3 || !hasGap(out, agentcore.GapRegionsUnreadable) {
		t.Errorf("observations = %d, gaps = %v", len(out.Observations), out.Gaps)
	}

	// The region order does not matter: a refused first region still lets the
	// next be read.
	out = sync(t, input(s2, keyCredential(), "eu-west-1", "us-east-1"))
	if len(out.Observations) != 3 || !hasGap(out, agentcore.GapRegionsUnreadable) {
		t.Errorf("eu first: observations = %d, gaps = %v", len(out.Observations), out.Gaps)
	}

	// With nothing readable anywhere, the pass fails with the first error.
	f.Refuse = map[string]bool{"eu-west-1": true, "us-east-1": true}
	s3 := act.NewServer(f)
	defer s3.Close()
	_, err := agentcore.New().Sync(context.Background(), input(s3, keyCredential(), "eu-west-1", "us-east-1"))
	if err == nil || connector.ProblemOf(err).Code != connector.CodeMissingPermission {
		t.Errorf("nothing read: err = %v", err)
	}
}

// A listing that keeps giving the same token ends as the page cap ends one: the
// gap is named with limit_reached, and the pass goes on.
func TestSync_ARepeatedTokenEndsTheListing(t *testing.T) {
	f := act.Sample()
	f.RepeatToken = true
	s := act.NewServer(f)
	defer s.Close()
	out := sync(t, input(s, keyCredential()))
	found := false
	for _, g := range out.Gaps {
		found = found || g.Name == agentcore.GapRuntimesUnreadable && g.Reason == connector.CodeLimitReached
	}
	if !found {
		t.Errorf("gaps = %+v, want %s with %s", out.Gaps, agentcore.GapRuntimesUnreadable, connector.CodeLimitReached)
	}
}

// A throttled call is tried again; a resource deleted between the list and its
// read is skipped; a part of a region the identity may not read is a gap, with
// the rest still reported; a region that refuses everything fails the pass.
func TestSync_KeepsGoingWhereAWSLetsIt(t *testing.T) {
	f := act.Sample()
	f.Throttle = 1
	f.Gone = map[string]bool{act.SampleTicketServer: true}
	s := act.NewServer(f)
	defer s.Close()
	out := sync(t, input(s, keyCredential()))
	if len(out.Observations) != 2 {
		t.Errorf("observations = %d: the support runtime and the gateway; the MCP runtime went away", len(out.Observations))
	}

	f = act.Sample()
	f.RefuseOps = map[string]bool{"ListGateways": true}
	s2 := act.NewServer(f)
	defer s2.Close()
	out = sync(t, input(s2, keyCredential()))
	if len(out.Observations) != 2 || !hasGap(out, agentcore.GapGatewaysUnreadable) {
		t.Errorf("observations = %d, gaps = %v", len(out.Observations), out.Gaps)
	}
	for _, g := range out.Gaps {
		if g.Name == agentcore.GapGatewaysUnreadable && g.Reason != connector.CodeMissingPermission {
			t.Errorf("reason = %s", g.Reason)
		}
	}

	f = act.Sample()
	f.RefuseOps = map[string]bool{"GetGatewayTarget": true}
	s3 := act.NewServer(f)
	defer s3.Close()
	out = sync(t, input(s3, keyCredential()))
	gateway := byFingerprint(out)["platform:bedrock-agentcore:"+arnPrefix+"gateway/"+act.SampleGateway]
	if len(list(gateway.Evidence["tools"])) != 4 || gateway.Evidence["connectors"] != nil || !hasGap(out, agentcore.GapTargetsUnreadable) {
		t.Errorf("gateway = %+v, gaps = %v", gateway.Evidence, out.Gaps)
	}

	f = act.Sample()
	f.RefuseOps = map[string]bool{"ListGateways": true, "ListAgentRuntimes": true}
	s4 := act.NewServer(f)
	defer s4.Close()
	if _, err := agentcore.New().Sync(context.Background(), input(s4, keyCredential())); err == nil {
		t.Error("a region that refuses everything did not fail the pass")
	}
}

// Only a gateway with something behind it that serves MCP is an MCP server. Any
// other is no agent either, and its targets are no tools.
func TestSync_OnlyAGatewayThatServesMCPIsListed(t *testing.T) {
	target := func(name, kind string, configuration map[string]any) map[string]any {
		return map[string]any{"name": name, "targetType": kind, "status": "READY", "targetConfiguration": configuration}
	}
	hosted := func(id string) map[string]any {
		return target(id, "CONNECTOR", map[string]any{"mcp": map[string]any{"connector": map[string]any{
			"source": map[string]any{"connectorId": id, "version": "1.0.0"}, "configurations": []any{}}}})
	}
	passthrough := func(protocol string) map[string]any {
		return target("through", "PASSTHROUGH", map[string]any{"http": map[string]any{"passthrough": map[string]any{
			"endpoint": "https://through.example.com/path?tenant=acme", "protocolType": protocol}}})
	}
	openai := target("openai", "CONNECTOR", map[string]any{"inference": map[string]any{"connector": map[string]any{
		"source": map[string]any{"connectorId": "openai"}}}})
	provider := target("our-models", "PROVIDER", map[string]any{"inference": map[string]any{"provider": map[string]any{
		"endpoint": "https://models.example.com"}}})
	behind := func(name, runtime string) map[string]any {
		return target(name, "AGENTCORE_RUNTIME", map[string]any{"http": map[string]any{"agentcoreRuntime": map[string]any{
			"arn": arnPrefix + "runtime/" + runtime}}})
	}
	runtime := behind("planner", act.SampleSupportAgent)
	unknown := target("later", "SOMETHING_NEW", map[string]any{"something": map[string]any{}})

	for _, tc := range []struct {
		name       string
		protocol   string
		targets    []map[string]any
		runtimes   []map[string]any
		refuse     string
		listed     bool
		tools      []string
		connectors []string
	}{
		{name: "an MCP gateway with no target yet", protocol: "MCP", listed: true},
		{name: "nothing behind it", listed: false},
		{name: "model providers only", targets: []map[string]any{openai, provider}, listed: false},
		{name: "an agent runtime only", targets: []map[string]any{runtime}, listed: false},
		{name: "an agent runtime and one that serves MCP", runtimes: act.Sample().Regions[act.SampleRegion].Runtimes,
			targets: []map[string]any{runtime, behind("tickets", act.SampleTicketServer)}, listed: true, tools: []string{"tickets"},
			connectors: []string{"agentcore-runtime:" + act.SampleSupportAgent, "agentcore-runtime:" + act.SampleTicketServer}},
		{name: "a passthrough to an agent", targets: []map[string]any{passthrough("A2A")}, listed: false},
		{name: "a passthrough to an MCP server", targets: []map[string]any{passthrough("MCP")}, listed: true,
			tools: []string{"through"}, connectors: []string{"mcp:through.example.com"}},
		{name: "hosted MCP servers by name, and one of AWS's own connectors", protocol: "MCP", listed: true,
			targets: []map[string]any{hosted("github"), hosted("web-search")},
			tools:   []string{"github", "web-search"}, connectors: []string{"mcp:github", "web-search"}},
		{name: "a hosted MCP server beside a model provider", targets: []map[string]any{hosted("linear"), openai}, listed: true,
			tools: []string{"linear"}, connectors: []string{"mcp:linear", "model-provider"}},
		{name: "a kind of target that is not known here", targets: []map[string]any{unknown}, listed: true,
			tools: []string{"later"}, connectors: []string{"something-new"}},
		{name: "targets that AWS will not list", targets: []map[string]any{openai}, refuse: "ListGatewayTargets", listed: true},
		{name: "a target that AWS lists and will not show", targets: []map[string]any{hosted("github"), runtime}, refuse: "GetGatewayTarget",
			listed: true, tools: []string{"github"}},
		{name: "only an agent runtime, which AWS lists and will not show", targets: []map[string]any{runtime}, refuse: "GetGatewayTarget", listed: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const id = "some-gateway-a1b2c3d4e5"
			gateway := map[string]any{"gatewayArn": arnPrefix + "gateway/" + id, "gatewayId": id, "name": "some-gateway", "status": "READY"}
			if tc.protocol != "" {
				gateway["protocolType"] = tc.protocol
			}
			var targets []map[string]any
			for i, target := range tc.targets {
				target = maps.Clone(target)
				target["targetId"] = fmt.Sprintf("TARGET%04d", i)
				targets = append(targets, target)
			}
			f := act.Sample()
			f.Regions = map[string]act.Region{act.SampleRegion: {Runtimes: tc.runtimes, Gateways: []map[string]any{gateway}, Targets: map[string][]map[string]any{id: targets}}}
			if tc.refuse != "" {
				f.RefuseOps = map[string]bool{tc.refuse: true}
			}
			s := act.NewServer(f)
			defer s.Close()
			out := sync(t, input(s, keyCredential()))

			o, listed := byFingerprint(out)["platform:bedrock-agentcore:"+arnPrefix+"gateway/"+id]
			if listed != tc.listed || hasGap(out, agentcore.GapGatewaysWithoutMCP) == tc.listed {
				t.Fatalf("listed = %v, want %v; gaps = %v", listed, tc.listed, out.Gaps)
			}
			if hasGap(out, agentcore.GapTargetsUnreadable) != (tc.refuse != "") {
				t.Errorf("gaps = %v", out.Gaps)
			}
			if !listed {
				return
			}
			if o.AgentType != "mcp_server" || !slices.Equal(list(o.Evidence["tools"]), tc.tools) || !slices.Equal(list(o.Evidence["connectors"]), tc.connectors) {
				t.Errorf("type = %s, tools = %v, connectors = %v", o.AgentType, o.Evidence["tools"], o.Evidence["connectors"])
			}
		})
	}
}

// A runtime id that is not of AWS's shape is left out rather than put in a URL.
func TestSync_UnrecognisedIDsAreLeftOut(t *testing.T) {
	f := act.Sample()
	region := f.Regions[act.SampleRegion]
	region.Runtimes = append(append([]map[string]any(nil), region.Runtimes...), map[string]any{
		"agentRuntimeArn": arnPrefix + "runtime/odd", "agentRuntimeId": "../odd", "agentRuntimeName": "odd", "status": "READY"})
	f.Regions[act.SampleRegion] = region
	s := act.NewServer(f)
	defer s.Close()
	out := sync(t, input(s, keyCredential()))
	if len(out.Observations) != 3 || !hasGap(out, agentcore.GapUnrecognisedResources) {
		t.Errorf("observations = %d, gaps = %v", len(out.Observations), out.Gaps)
	}
}

// The same account read twice is the same content.
func TestSync_ARepeatIsTheSameContent(t *testing.T) {
	s := act.NewServer(act.Sample())
	defer s.Close()
	first := sync(t, input(s, keyCredential()))
	in := input(s, keyCredential())
	in.Now = in.Now.Add(-time.Hour)
	second := sync(t, in)
	if len(first.Observations) != len(second.Observations) {
		t.Fatalf("%d then %d observations", len(first.Observations), len(second.Observations))
	}
	for i := range first.Observations {
		if first.Observations[i].ContentSHA256() != second.Observations[i].ContentSHA256() {
			t.Errorf("observation %d changed", i)
		}
	}
}

// Settings that name no region, a region that is not one, or half a key are
// refused naming no secret.
func TestSync_RefusesBadSettings(t *testing.T) {
	s := act.NewServer(act.Sample())
	defer s.Close()
	check := func(name string, in connector.Input) {
		t.Helper()
		_, err := agentcore.New().Sync(context.Background(), in)
		if p := connector.ProblemOf(err); err == nil || p.Code != connector.CodeNotConnected {
			t.Errorf("%s: err = %v", name, err)
		} else if strings.Contains(p.Message, act.SampleSecretAccessKey) {
			t.Errorf("%s: the message holds the secret", name)
		}
	}
	bad := input(s, keyCredential())
	bad.Settings[awsread.SettingRegions] = "us-east"
	check("not a region", bad)
	none := input(s, keyCredential())
	none.Settings = map[string]string{}
	check("no region", none)
	check("half a key", input(s, map[string]string{awsread.FieldSecretAccessKey: act.SampleSecretAccessKey}))
	check("half a key, the id", input(s, map[string]string{awsread.FieldAccessKeyID: act.SampleAccessKeyID}))
}

// With no credential the default chain is used: an environment key, checked
// with STS first, signs the reads.
func TestSync_DefaultChainReadsTheFake(t *testing.T) {
	awsreadtest.Isolate(t)
	t.Setenv("AWS_ACCESS_KEY_ID", act.SampleAccessKeyID)
	t.Setenv("AWS_SECRET_ACCESS_KEY", act.SampleSecretAccessKey)
	sts := awsreadtest.NewSTS(t)
	s := act.NewServer(act.Sample())
	defer s.Close()

	r := connector.Runner{
		Client:    connectortest.Options(),
		Now:       func() time.Time { return connectortest.Now },
		Endpoints: map[string]string{"sts": sts.URL, "agentcore": s.URL},
	}
	results, err := r.Run(context.Background(), []connector.Job{{
		Connector:  agentcore.New(),
		Settings:   map[string]string{awsread.SettingRegions: act.SampleRegion},
		Credential: map[string]string{},
	}})
	if err != nil || len(results) != 1 {
		t.Fatalf("run = %d results, %v", len(results), err)
	}
	res := results[0]
	if res.Status != connector.StatusUsed || res.Output == nil || len(res.Output.Observations) != 3 {
		t.Fatalf("status = %s, problem = %+v, output = %+v", res.Status, res.Problem, res.Output)
	}
	connectortest.Check(t, agentcore.New().Info(), res.Output)
	if sts.CallerIdentityCalls() != 1 {
		t.Errorf("GetCallerIdentity calls = %d, want 1", sts.CallerIdentityCalls())
	}
}

// A role is assumed with the key, and the reads are signed with the role's
// credentials, which the fake does not know: the assume call is what counts.
func TestSync_AssumesTheRole(t *testing.T) {
	awsreadtest.Isolate(t)
	sts := awsreadtest.NewSTS(t)
	sts.RoleKeyID, sts.RoleSecret = act.SampleAccessKeyID, act.SampleSecretAccessKey
	s := act.NewServer(act.Sample())
	defer s.Close()
	in := input(s, keyCredential())
	in.Endpoints["sts"] = sts.URL
	in.Settings[awsread.SettingRoleARN] = "arn:aws:iam::" + act.SampleAccount + ":role/discover-read"
	out := sync(t, in)
	if len(out.Observations) != 3 {
		t.Errorf("observations = %d", len(out.Observations))
	}
	calls := sts.AssumeCalls()
	if len(calls) != 1 || calls[0].SessionName != "trustabl-discover" {
		t.Errorf("assume calls = %+v", calls)
	}
}

// No credential the default chain finds, and one STS refuses, are both a
// missing credential.
func TestSync_FailedCallerIdentityIsNotConnected(t *testing.T) {
	awsreadtest.Isolate(t)
	sts := awsreadtest.NewSTS(t)
	s := act.NewServer(act.Sample())
	defer s.Close()
	in := input(s, map[string]string{})
	in.Endpoints["sts"] = sts.URL

	_, err := agentcore.New().Sync(context.Background(), in)
	if p := connector.ProblemOf(err); err == nil || p.Code != connector.CodeNotConnected {
		t.Errorf("no credential: err = %v", err)
	}

	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAENVKEY0000000001")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "env-secret-value-0001")
	sts.Refuse(http.StatusForbidden)
	_, err = agentcore.New().Sync(context.Background(), in)
	p := connector.ProblemOf(err)
	if err == nil || p.Code != connector.CodeNotConnected {
		t.Fatalf("STS refused: err = %v", err)
	}
	if strings.Contains(p.Message, "env-secret-value-0001") {
		t.Error("the message holds the secret")
	}
	if s.Calls["ListAgentRuntimes"] != 0 {
		t.Error("AgentCore was read with a credential STS refused")
	}
}

func runner(s *act.Server, log *slog.Logger) connector.Runner {
	return connector.Runner{
		Client:    connectortest.Options(),
		Now:       func() time.Time { return connectortest.Now },
		Endpoints: map[string]string{"agentcore": s.URL},
		Log:       log,
	}
}

func job() connector.Job {
	return connector.Job{
		Connector:  agentcore.New(),
		Settings:   map[string]string{awsread.SettingRegions: act.SampleRegion},
		Credential: keyCredential(),
	}
}

func TestRunner_ReadsTheAccount(t *testing.T) {
	s := act.NewServer(act.Sample())
	defer s.Close()
	r := runner(s, nil)
	results, err := r.Run(context.Background(), []connector.Job{job()})
	if err != nil || len(results) != 1 {
		t.Fatalf("run = %d results, %v", len(results), err)
	}
	res := results[0]
	if res.Status != connector.StatusUsed || res.Output == nil || len(res.Output.Observations) != 3 {
		t.Fatalf("status = %s, problem = %+v, output = %+v", res.Status, res.Problem, res.Output)
	}
	connectortest.Check(t, agentcore.New().Info(), res.Output)
	names := make([]string, len(res.Gaps))
	for i, g := range res.Gaps {
		names[i] = g.Name
	}
	if !reflect.DeepEqual(names, []string{agentcore.GapRuntimeTools, agentcore.GapUnlistedRegions}) {
		t.Errorf("gaps = %v", res.Gaps)
	}
	for _, g := range res.Gaps {
		if g.Reason != connector.CodeNotVisible {
			t.Errorf("gap %s reason = %s", g.Name, g.Reason)
		}
	}
}

// A healthy account with nothing in it is used, not failed.
func TestRunner_AnEmptyAccountIsUsed(t *testing.T) {
	f := act.Sample()
	f.Regions[act.SampleRegion] = act.Region{}
	s := act.NewServer(f)
	defer s.Close()
	r := runner(s, nil)
	results, err := r.Run(context.Background(), []connector.Job{job()})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusUsed || res.Output == nil || len(res.Output.Observations) != 0 || res.Output.Read < 1 {
		t.Fatalf("status = %s, problem = %+v, output = %+v", res.Status, res.Problem, res.Output)
	}
	connectortest.Check(t, agentcore.New().Info(), res.Output)
}

// A credential AWS answers 401 to fails the pass, and neither the problem nor
// the log holds the key.
func TestRunner_ARefusedKeyFailsWithoutEchoing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Amzn-ErrorType", "UnrecognizedClientException")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	s := &act.Server{Server: srv}
	var logs bytes.Buffer
	r := runner(s, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	j := job()
	results, err := r.Run(context.Background(), []connector.Job{j})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusFailed || res.Problem == nil || res.Problem.Code != connector.CodeCredentialRefused {
		t.Fatalf("status = %s, problem = %+v", res.Status, res.Problem)
	}
	for _, secret := range []string{act.SampleSecretAccessKey, act.SampleAccessKeyID} {
		if strings.Contains(res.Problem.Message, secret) || strings.Contains(logs.String(), secret) {
			t.Errorf("%q reached the problem or the log", secret[:6])
		}
	}
}

func TestDetect_ReadsTheAWSVariables(t *testing.T) {
	av, err := agentcore.New().Detect(context.Background(), connectortest.FakeEnv{Home: "/home/dana", Vars: map[string]string{
		"AWS_ACCESS_KEY_ID": act.SampleAccessKeyID, "AWS_SECRET_ACCESS_KEY": act.SampleSecretAccessKey, "AWS_REGION": "eu-west-1",
	}}.Env())
	if err != nil {
		t.Fatal(err)
	}
	if !av.Detected || av.From != "AWS_ACCESS_KEY_ID" || av.Settings[awsread.SettingRegions] != "eu-west-1" ||
		av.Credential[awsread.FieldAccessKeyID] != act.SampleAccessKeyID {
		t.Errorf("Detect = %+v", av)
	}
	if strings.Contains(av.From, act.SampleAccessKeyID) {
		t.Error("From holds a value")
	}
	av, err = agentcore.New().Detect(context.Background(), connectortest.FakeEnv{}.Env())
	if err != nil || av.Detected || av.Credential != nil {
		t.Errorf("an empty machine: %+v, %v", av, err)
	}
}

// The whole path with a role and no key anywhere: the source is set up with
// its regions alone, detection connects it, and the run signs its reads with
// what the role's address gives. It is the same with roles only.
func TestRole_FromDetectionToTheReads(t *testing.T) {
	for name, newConnector := range map[string]func() *agentcore.Connector{"default chain": agentcore.New, "roles only": agentcore.NewRolesOnly} {
		t.Run(name, func(t *testing.T) {
			awsreadtest.Isolate(t)
			sts := awsreadtest.NewSTS(t)
			s := act.NewServer(act.Sample())
			defer s.Close()
			role := awsreadtest.NewRoleEndpoint(t, act.SampleAccessKeyID, act.SampleSecretAccessKey)
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", role)

			reg, err := connector.NewRegistry(newConnector())
			if err != nil {
				t.Fatal(err)
			}
			plan, err := detect.Survey(context.Background(), detect.Options{Registry: reg, Yes: true, Machine: detecttest.Machine{GOOS: "linux", Vars: map[string]string{
				detect.VarName(agentcore.ID, "regions"): act.SampleRegion, "AWS_CONTAINER_CREDENTIALS_FULL_URI": role,
			}}.Machine()})
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			r := connector.Runner{
				Client: connectortest.Options(), Now: func() time.Time { return connectortest.Now },
				Endpoints: map[string]string{"sts": sts.URL, "agentcore": s.URL},
				Log:       slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
			}
			results, err := r.Run(context.Background(), plan.Jobs())
			if err != nil || len(results) != 1 {
				t.Fatalf("%d results, %v; the source is %q (%s)", len(results), err, plan.Sources[0].Status, plan.Sources[0].Why)
			}
			res := results[0]
			if res.Output == nil || len(res.Output.Observations) != 3 || sts.CallerIdentityCalls() != 1 {
				t.Fatalf("status = %s, problem = %v, caller identity calls = %d", res.Status, res.Problem, sts.CallerIdentityCalls())
			}
			for _, v := range []string{act.SampleAccessKeyID, act.SampleSecretAccessKey, "role-token", role} {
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
	info := agentcore.NewRolesOnly().Info()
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
	av, err := agentcore.NewRolesOnly().Detect(context.Background(), connectortest.FakeEnv{Vars: map[string]string{
		"AWS_ACCESS_KEY_ID": act.SampleAccessKeyID, "AWS_SECRET_ACCESS_KEY": act.SampleSecretAccessKey, "AWS_REGION": "eu-west-1",
	}}.Env())
	if err != nil || av.Detected || av.Credential != nil || av.Settings["regions"] != "eu-west-1" {
		t.Errorf("Detect = %+v, %v", av, err)
	}
}

// With roles only, a key reads nothing, in the input or in the environment.
func TestSync_RolesOnlyUsesNoKey(t *testing.T) {
	awsreadtest.Isolate(t)
	s := act.NewServer(act.Sample())
	defer s.Close()
	sts := awsreadtest.NewSTS(t)
	sync := func(cred map[string]string) error {
		in := input(s, cred)
		in.Endpoints["sts"] = sts.URL
		_, err := agentcore.NewRolesOnly().Sync(context.Background(), in)
		return err
	}
	given := sync(keyCredential())
	t.Setenv("AWS_ACCESS_KEY_ID", act.SampleAccessKeyID)
	t.Setenv("AWS_SECRET_ACCESS_KEY", act.SampleSecretAccessKey)
	for name, err := range map[string]error{"in the input": given, "in the environment": sync(nil)} {
		if err == nil || connector.ProblemOf(err).Code != connector.CodeNotConnected || !strings.Contains(err.Error(), "with an IAM role only") {
			t.Errorf("a key %s: %v", name, err)
		}
	}
	if sts.CallerIdentityCalls() != 0 || s.Calls["ListAgentRuntimes"] != 0 {
		t.Error("the key was used")
	}
}
