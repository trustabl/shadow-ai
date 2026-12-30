package schema

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// plantedSecrets are the shapes a credential turns up in. They are made up, or
// the vendors' own documentation examples.
var plantedSecrets = []string{
	"sk-" + "ant-api03-AbCdEfGhIjKlMnOpQrStUvWxYz0123456789AbCdEf",
	"ghp" + "_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789",
	"AKIA" + "IOSFODNN7EXAMPLE",
	"q3Zt8LwX1vB7nK2mR9sY4dF6hJ0pC5gT/aE+uI1o",
	"xox" + "b-123456789012-123456789012-AbCdEfGhIjKlMnOpQrStUvWx",
	"eyJ" + "hbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N",
	"dGhpcyBpcyBhIGxvbmcgYmFzZTY0IHNlY3JldCB2YWx1ZQ==",
	"---" + "--BEGIN PRIVATE KEY-----",
	"postgres://svc:hunter2hunter2@db.corp.test/app",
	"svc:hunter2hunter2@db.corp.test",
	"9f2c4a7e1b3d5f60718293a4b5c6d7e8f9012345",
	// A credential with something stuck on the front of it.
	"ci-AKIA" + "IOSFODNN7EXAMPLE",
	"agent_ghp" + "_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789",
}

// markedSecret reports whether a planted secret bears a credential's mark, which
// is what still refuses it in a field whose real values are random. The others
// are the schema's stated limit there (evidenceField.highEntropy).
func markedSecret(s string) bool {
	return credentialMark(s)
}

// The privacy test. A secret planted in any string an observation
// carries is refused: the observation does not get through, whichever field
// held it, and the reason sent back never repeats the value. This is the
// choice the schema makes: refuse, loudly, rather than store the rest and
// drop the field, because a collector that sends one is misconfigured and
// should hear about it (a receiver takes the same line).
func TestSecret_PlantedInAnyFieldIsRefusedAndNeverEchoed(t *testing.T) {
	plant := func(t *testing.T, o map[string]any, secret, field string) {
		t.Helper()
		report, refused := ParseReport(reportBody(t, o), testNow)
		requireNotNil(t, report)
		assertEmpty(t, report.Observations, "%s: an observation holding %q got through", field, secret)
		requireLen(t, refused, 1, field)
		assertEqual(t, field, refused[0].Field)
		whole := mustJSON(t, refused)
		assertNotContains(t, string(whole), secret, "%s: the refusal repeats the value", field)
	}

	for _, secret := range plantedSecrets {
		// The observation's own text fields.
		for _, field := range []string{"name", "person", "source", "fingerprint"} {
			o := goodObservation()
			o[field] = secret
			plant(t, o, secret, field)
		}
		// The parts of a fingerprint.
		parts := []string{"repo:github.com/acme/agents:" + secret, "process:" + secret}
		if markedSecret(secret) {
			parts = append(parts, "platform:copilot-studio:"+secret, "oauth:"+secret+":dana@corp.test")
		}
		for _, fp := range parts {
			o := goodObservation()
			o["fingerprint"] = fp
			plant(t, o, secret, "fingerprint")
		}
		// A path that holds one further in.
		o := goodObservation()
		o["evidence"] = map[string]any{"kind": "file", "path": "~/tokens/" + secret}
		if strings.Contains(secret, "9f2c4a7e") {
			// All hex: a package store's directory looks just the same.
			o["evidence"] = map[string]any{"kind": "repo_file", "path": "tokens/" + secret}
		}
		plant(t, o, secret, "evidence.path")
		// Every string field of every kind of evidence.
		for kind, fields := range evidenceSchema {
			base := goodEvidence(t, kind)
			for _, f := range fields {
				if _, isString := base[f.name].(string); !isString {
					continue
				}
				if f.highEntropy && !markedSecret(secret) {
					continue
				}
				e := copyEvidence(base)
				e[f.name] = secret
				o := goodObservation()
				o["evidence"] = e
				plant(t, o, secret, "evidence."+f.name)
			}
			// Every list, beside a value the list takes.
			for _, f := range fields {
				list, isList := base[f.name].([]any)
				if !isList {
					continue
				}
				e := copyEvidence(base)
				e[f.name] = []any{list[0], secret}
				o := goodObservation()
				o["evidence"] = e
				plant(t, o, secret, "evidence."+f.name)
			}
		}
	}
}

// A field the schema does not have is refused, under a name that cannot carry
// the value it was hiding in.
func TestSecret_AFieldNamedForASecretIsNotEchoed(t *testing.T) {
	for _, secret := range append([]string{"a3f9c1e7b2d84f60a3f9c1e7b2d84f60"}, plantedSecrets...) {
		o := goodObservation()
		o[secret] = "x"
		_, refused := ParseReport(reportBody(t, o), testNow)
		requireLen(t, refused, 1)
		assertEqual(t, Refusal{Index: 0, Field: "", Reason: ReasonNotInSchema}, refused[0], secret)

		e := goodEvidence(t, "file")
		e[secret] = "x"
		o = goodObservation()
		o["evidence"] = e
		_, refused = ParseReport(reportBody(t, o), testNow)
		requireLen(t, refused, 1)
		assertEqual(t, Refusal{Index: 0, Field: "evidence", Reason: ReasonNotInSchema}, refused[0], secret)
	}
}

// What is high in entropy by nature gets through where the schema says so,
// and what merely looks long and mixed does not get refused as a credential:
// each of these is a real name from a real inventory.
func TestSecret_DoesNotCatchOrdinaryNames(t *testing.T) {
	for _, s := range []string{
		"CustomerSupportTriageAgent",
		"GoogleCloudPlatformServiceAccount1",
		"XMLHttpRequestDownloadManagerV2",
		"customer_support_triage_agent_v2",
		"api/v1/chat/completions",
		"Library/Application/Support/Cursor",
		"Applications/Microsoft365/Word",
		"Cursor/v1/resources/app",
		"MyAgentToolRunnerForAcme",
		"sk-learn",
		"hf_transfer",
		"npm_package_manager_thing",
		"pk_checkout_agent",
		"ASIAN-cuisine-recommender",
		"7f3a9c1e-0000-4000-8000-000000000001",
	} {
		assertFalse(t, looksSecret(s), s)
	}
	for _, s := range []string{
		"key,AKIA" + "IOSFODNN7EXAMPLE",
		"(AKIA" + "IOSFODNN7EXAMPLE)",
		"sk-" + "ant-api03-AbCdEfGhIjKlMnOpQrStUvWx",
		"git" + "hub_pat_11ABCDEFG0abcdefghijkl_mnopqrstuvwxyz",
	} {
		assertTrue(t, looksSecret(s), s)
	}
	assertTrue(t, pathLooksSecret("~/.config/ghp"+"_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789/x"))
	assertFalse(t, pathLooksSecret("~/.pnpm/opencode-ai@1.0.0_"+strings.Repeat("a1", 16)+"/x"), "a package store's hash is hex")
}

// goodEvidence is one acceptable object of a kind, with every field the kind
// allows set, so a test can plant in each.
func goodEvidence(t *testing.T, kind string) map[string]any {
	t.Helper()
	examples := map[string]map[string]any{
		"repo_file":          {"path": "src/a.py", "start_line": 1, "sdk": "openai_agents", "language": "python", "contract_id": "ctr_1a2b3c4d", "commit": strings.Repeat("ab", 20)},
		"file":               {"path": "~/.claude/settings.json", "sha256": strings.Repeat("9f", 32)},
		"process":            {"process": "claude", "path": "/usr/local/bin/claude", "version": "2.1.0", "sha256": strings.Repeat("9f", 32)},
		"installed_app":      {"app": "Grok", "version": "1.4", "publisher": "xAI", "path": "/Applications/Grok.app"},
		"npm_package":        {"package": "opencode-ai", "version": "1.0.0", "path": "/usr/local/lib/node_modules/opencode-ai"},
		"python_package":     {"package": "aider-chat", "version": "1.0.0", "path": "/usr/lib/python3/dist-packages/aider"},
		"ide_extension":      {"extension": "anthropic.claude-code", "publisher": "anthropic", "version": "2.1.0", "ide": "vscode"},
		"browser_extension":  {"extension": "abcdefghijklmnop", "version": "1.0.0", "browser": "chrome"},
		"network_connection": {"host": "api.anthropic.com", "port": 443, "process": "claude"},
		"oauth_grant":        {"provider": "okta", "client_id": "0oa19bntll839dKi6698", "scopes": []any{"okta.users.read"}, "granted_at": "2026-10-01T00:00:00Z"},
		"log_event":          {"provider": "okta", "event": "user.session.start", "event_id": "7f3a9c1e", "at": "2026-11-08T12:00:00Z"},
		"platform_record": {"platform": "copilot-studio", "agent_id": "cr123_supportAgent", "environment": "default",
			"tools": []any{"Send an email (V2)"}, "connectors": []any{"shared_office365"}, "knowledge": []any{"sharepoint:contoso.sharepoint.com"},
			"built_with": "copilot-studio", "publishers": []any{"custom"}, "channels": []any{"teams"}, "versions": []any{"1.2.0"},
			"status": "available", "agent_identity": "1b7313c4-05d0-4a08-88e3-7b76c003a0a2", "blueprint": "00001111-aaaa-2222-bbbb-3333cccc4444",
			"identity_state": "enabled", "person_roles": []any{"sponsor"}},
		"agent_card": {"host": "agent.corp.test", "port": 8443, "provider": "Acme", "version": "1.2.0", "skills": []any{"Route planner"},
			"endpoints": []any{"jsonrpc:agent.corp.test"}, "auth": []any{"oauth2"}, "signature": "verified", "extended_card": true},
		"workload": {"workload": "deployment/support-agent", "cluster": "prod-1", "namespace": "agents", "image": "registry.corp.test/agents/support:1.2.3", "source": "github.com/acme/agents"},
	}
	e, ok := examples[kind]
	requireTrue(t, ok, "add an example for evidence kind %s", kind)
	e["kind"] = kind
	for _, f := range evidenceSchema[kind] {
		requireContains(t, e, f.name, "the %s example leaves out %s, so nothing plants in it", kind, f.name)
	}
	report, refused := ParseReport(reportBody(t, withEvidence(e)), testNow)
	requireEmpty(t, refused, kind)
	requireLen(t, report.Observations, 1)
	return e
}

func withEvidence(e map[string]any) map[string]any {
	o := goodObservation()
	o["evidence"] = e
	return o
}

func copyEvidence(e map[string]any) map[string]any {
	out := make(map[string]any, len(e))
	for k, v := range e {
		out[k] = v
	}
	return out
}

// The field list is the privacy review. Adding a field to what an observation
// or a report carries, or to any kind of evidence, fails here until the field
// is listed with why a reviewer needs it.
func TestProjection_EveryFieldIsJustified(t *testing.T) {
	justified := map[string]string{
		// The observation (agent, collector, source, time, evidence, confidence).
		"Observation.schema_version": "says how to read the rest",
		"Observation.kind":           "a lead is not an agent record",
		"Observation.collector":      "required field",
		"Observation.source":         "required field: which machine, repo or tenant",
		"Observation.observed_at":    "required field",
		"Observation.layer":          "agent field",
		"Observation.agent_type":     "agent field",
		"Observation.name":           "agent field; at most 200 plain characters",
		"Observation.fingerprint":    "agent field; the dedupe key",
		"Observation.confidence":     "required field",
		"Observation.evidence":       "required field; allowed values listed below",
		"Observation.person":         "a lead is tied to a person; an address, which the schema allows",
		"Observation.connector":      "which connector made it, so a reviewer can find where to look",
		"Observation.role":           "what the connector says it is for: found, identity, access, risk or control",
		"Observation.keys":           "what two connectors match one thing by; each is a form the schema lists, with hashes for names and serials, never a raw serial or a name",
		"Observation.attributes":     "what a device, principal, grant, control or part says, from the lists below",

		// The report: what coverage needs and nothing about an agent.
		"Report.schema_version":    "says how to read the rest",
		"Report.collector":         "must match the token",
		"Report.reported_at":       "the coverage record's last report time",
		"Report.machine":           "the machine this report speaks for; a device name, which the schema allows",
		"Report.interval_seconds":  "when a silent collector counts as not reporting",
		"Report.lag_seconds":       "how stale its source can be, so a late platform inventory does not read as live",
		"Report.expected_machines": "device names, so a machine with no report is listed",
		"Report.not_covered":       "named gaps",
		"Report.observations":      "the observations",

		// Evidence: file, process, token, log line.
		"repo_file.path":                 "the file, relative to the repo",
		"repo_file.start_line":           "where in the file",
		"repo_file.sdk":                  "what the scanner matched",
		"repo_file.language":             "what the scanner matched",
		"repo_file.contract_id":          "the contract it came from",
		"repo_file.commit":               "the version scanned",
		"file.path":                      "the file; its contents never",
		"file.sha256":                    "which build of it, without the bytes",
		"process.process":                "the process's name; never its command line or environment",
		"process.path":                   "the binary",
		"process.version":                "so an upgrade reads as an upgrade",
		"process.sha256":                 "which build",
		"installed_app.app":              "the app's name",
		"installed_app.version":          "so an upgrade reads as an upgrade",
		"installed_app.publisher":        "tells two apps of a name apart",
		"installed_app.path":             "where it is installed",
		"npm_package.package":            "the package",
		"npm_package.version":            "so an upgrade reads as an upgrade",
		"npm_package.path":               "where it is installed",
		"python_package.package":         "the package",
		"python_package.version":         "so an upgrade reads as an upgrade",
		"python_package.path":            "where it is installed",
		"ide_extension.extension":        "the extension",
		"ide_extension.publisher":        "tells two extensions of a name apart",
		"ide_extension.version":          "so an upgrade reads as an upgrade",
		"ide_extension.ide":              "which IDE",
		"browser_extension.extension":    "the extension; never what the browser visited",
		"browser_extension.version":      "so an upgrade reads as an upgrade",
		"browser_extension.browser":      "which browser",
		"network_connection.host":        "the model endpoint's host; never a path, a query or a body",
		"network_connection.port":        "tells an endpoint from a proxy",
		"network_connection.process":     "which process made the connection",
		"oauth_grant.provider":           "which identity system",
		"oauth_grant.client_id":          "which client holds the grant; the token itself never",
		"oauth_grant.scopes":             "what the grant reaches",
		"oauth_grant.granted_at":         "how long it has been held",
		"log_event.provider":             "which log",
		"log_event.event":                "the event's type; never the line",
		"log_event.event_id":             "lets a reviewer find the line in the customer's own log",
		"log_event.at":                   "when it happened",
		"platform_record.platform":       "which platform",
		"platform_record.agent_id":       "the platform's id for it",
		"platform_record.environment":    "which of the platform's environments",
		"platform_record.tools":          "what the agent's planner can call, by name, which is what a contract on it allows; never the inputs",
		"platform_record.connectors":     "which outside systems those tools reach, by the platform's connector id",
		"platform_record.knowledge":      "what it reads, by kind and host; never a path or a document",
		"platform_record.built_with":     "which platform built an agent Microsoft's registry lists",
		"platform_record.publishers":     "who published it: Microsoft, a partner, the organization, or its creator sharing it",
		"platform_record.channels":       "where people reach it: Copilot, Teams, Outlook",
		"platform_record.versions":       "which versions are out",
		"platform_record.status":         "whether it is available, blocked or waiting for an admin",
		"platform_record.agent_identity": "its Entra agent identity, which links it to its record",
		"platform_record.blueprint":      "the blueprint its identity was made from",
		"platform_record.identity_state": "whether its identity can sign in",
		"platform_record.person_roles":   "what the observation's person is to it: owner, sponsor or holder of its key; never the person, who is the observation's own field",
		"workload.workload":              "the workload",
		"workload.cluster":               "which cluster",
		"workload.namespace":             "where in the cluster",
		"workload.image":                 "which image",
		"agent_card.host":                "the host whose card it is",
		"agent_card.port":                "the port the card was read on",
		"agent_card.provider":            "who the card says provides the agent; a claim",
		"agent_card.version":             "the agent's version, by its card",
		"agent_card.skills":              "what the card says the agent offers, by name; never an example input",
		"agent_card.endpoints":           "where the card says it is served, as binding and host; never a path",
		"agent_card.auth":                "the kinds of authentication the card asks of a caller; never a key",
		"agent_card.signature":           "whether the card was signed and the signature held, so a claim reads as one",
		"agent_card.extended_card":       "whether an authenticated extended card exists, which is never requested without credentials",
		"workload.source":                "the repo the image was built from, from its labels, which links a running image to its code; host and path only",

		// Evidence only version 2 knows, and the attributes of each kind of
		// observation other than agent and lead.
		"api_record.provider":                      "which provider the record came from",
		"api_record.endpoint":                      "which endpoint returned it, as a path template; never a query or a body",
		"api_record.record_id":                     "lets a reviewer find the record in the provider's own console",
		"api_record.sha256":                        "which version of the record, without the record",
		"attributes.device.device":                 "the machine's name, which a report may already name",
		"attributes.device.os":                     "which kind of machine it is, so a reviewer knows where to look",
		"attributes.device.os_version":             "so an old system reads as one",
		"attributes.device.managed_by":             "which tool manages the machine, so an unmanaged one stands out",
		"attributes.device.owner":                  "who the machine is assigned to, as an address, which the schema allows",
		"attributes.device.posture_failed":         "which of the managing tool's checks the machine fails, by name",
		"attributes.principal.address":             "who or what the principal is, as an address; one of this or principal_id",
		"attributes.principal.principal_id":        "the provider's id for a principal with no address; one of this or address",
		"attributes.principal.principal_type":      "a person, a service account, an application or an agent identity, which decides what to ask of it",
		"attributes.principal.provider":            "which identity system holds it",
		"attributes.principal.status":              "whether it can still sign in",
		"attributes.grant.provider":                "which identity system gave the grant",
		"attributes.grant.client_id":               "which client holds the grant; the token itself never",
		"attributes.grant.scopes":                  "what the grant reaches",
		"attributes.grant.person":                  "who gave it",
		"attributes.grant.granted_at":              "how long it has been held",
		"attributes.grant.admin_consent":           "whether an administrator gave it for everyone, which widens who is exposed",
		"attributes.grant.app":                     "the app's name, as the provider shows it",
		"attributes.control.mechanism":             "which control it is",
		"attributes.control.strength":              "how hard the control is to get around, from 0 to 4",
		"attributes.control.mode":                  "whether it only watches or also blocks",
		"attributes.control.target":                "the agent it governs, by an agent key",
		"attributes.part.part_type":                "which kind of part: a skill, subagent, plugin, hook, settings file or file of instructions",
		"attributes.part.client":                   "which tool the part belongs to, by its signature id",
		"attributes.part.scope":                    "who the part applies to: managed, user, project, plugin or skill",
		"attributes.part.name":                     "the part's name, at most 200 plain characters",
		"attributes.part.managed_source":           "how a managed part was delivered",
		"attributes.part.plugin":                   "which plugin brought the part",
		"attributes.part.marketplace":              "where the plugin was offered, by name",
		"attributes.part.marketplace_source":       "where that marketplace is read from, by name",
		"attributes.part.model":                    "which model the part asks for",
		"attributes.part.event":                    "which event a hook runs on",
		"attributes.part.version":                  "so an upgrade reads as an upgrade",
		"attributes.part.enabled":                  "whether the part is switched on",
		"attributes.part.tools":                    "which tools the part may call, by name; never a call's arguments",
		"attributes.part.handler":                  "what kind of thing a hook runs; never the command",
		"attributes.part.matcher":                  "which tool names a hook applies to, a pattern and not a command",
		"attributes.part.program":                  "which program a hook or settings file names, as a slug",
		"attributes.part.control":                  "whether this hook is one the agent's control rests on",
		"attributes.part.rules":                    "how many allow, ask and deny rules a settings file holds; never the rules",
		"attributes.part.default_mode":             "which permission mode a settings file starts in",
		"attributes.part.disable_all_hooks":        "whether a managed settings file turns every hook off",
		"attributes.part.allow_managed_hooks_only": "whether a managed settings file allows only managed hooks",
		"attributes.part.flags":                    "which risky settings are on, from a short list",

		// The report blocks of version 2. Each is names, counts, ids and words from
		// closed lists, never a value an agent or a person typed beyond a name.
		"Report.tool":               "which tool made the report, so a reviewer knows what to trust",
		"Report.run":                "which run and which part of it this report is, so parts can be put back together",
		"Report.sources":            "what each connector did in the run",
		"Report.recommendations":    "which connectors would show more, by column",
		"Report.agents":             "what the run found, one entry per agent",
		"Report.setups":             "the agent setup of each repo",
		"Tool.name":                 "the tool's name, as a slug",
		"Tool.version":              "which build made the report",
		"Tool.signatures":           "the date of the signature list used, so a stale list reads as one",
		"Run.id":                    "an id the tool made for the run: random, not about a machine or a person",
		"Run.part":                  "which part of the run this report is",
		"Run.parts":                 "how many parts the run has",
		"Run.interactive":           "whether a person was there to answer prompts, which changes what could be read",
		"Run.pseudonymized":         "says that the names in the report are stand-ins, so nobody looks for the people behind them",
		"SourceEntry.id":            "the connector's id",
		"SourceEntry.roles":         "what the connector is for, from the list of roles",
		"SourceEntry.status":        "whether the connector was used, partly or not",
		"SourceEntry.tested":        "whether it was tried live",
		"SourceEntry.observations":  "how many observations it gave",
		"SourceEntry.gaps":          "what it could not read, as the report's gap words",
		"SourceEntry.problem":       "why it failed, from a short list; never the provider's message",
		"SourceEntry.last_ok":       "when it last worked",
		"Recommendation.column":     "which column of the result the advice is for",
		"Recommendation.agents":     "how many agents are in that column",
		"Recommendation.connectors": "which connectors would add to it, by id",
		"Agent.id":                  "a hash of the primary key, so an agent has one id in every report",
		"Agent.aliases":             "ids this agent had before two records were merged",
		"Agent.name":                "agent field; at most 200 plain characters",
		"Agent.agent_type":          "agent field, from the list of types",
		"Agent.layer":               "agent field, 1 to 4",
		"Agent.keys":                "what the agent is matched by, each in a form the schema lists",
		"Agent.primary_key":         "the key the id comes from, which must be the best ranked of the keys",
		"Agent.fingerprints":        "the fingerprints of its observations, which the schema already allows",
		"Agent.devices":             "which machines it was seen on, by device name",
		"Agent.owner":               "who it belongs to and how that is known",
		"Agent.unowned":             "says no owner was found",
		"Agent.touches":             "what it reaches",
		"Agent.risks":               "which risk signals it has, as counts",
		"Agent.score":               "a number from 0 to 100 for how risky it is",
		"Agent.band":                "that number as low, medium or high",
		"Agent.factors":             "what made up the score",
		"Agent.score_partial":       "says some checks could not run",
		"Agent.not_checked":         "which checks could not run, by name",
		"Agent.stage":               "how far the agent is controlled",
		"Agent.control":             "the strongest control on it",
		"Agent.parts":               "what its setup holds, by type and name; never a file's contents",
		"Agent.parts_read":          "says its parts were looked for and not read",
		"Agent.isolation":           "how far it is walled off",
		"Agent.action":              "what to do about it, from a short list",
		"Agent.confidence":          "how sure the run is that it is an agent",
		"Agent.sources":             "which connectors saw it",
		"Agent.third_party_only":    "says only another vendor's connector saw it",
		"Agent.observations":        "the digests of the observations it was built from, so a reviewer can find them",
		"Owner.person":              "an address, which the schema allows",
		"Owner.account":             "a short account name where only the account is known",
		"Owner.via":                 "how the owner was found, from a short list",
		"Owner.strength":            "whether that way is strong or weak",
		"Touch.kind":                "what sort of thing it reaches",
		"Touch.value":               "its name; a scope, a host or a token's name, never a token",
		"Risk.signal":               "which kind of risk",
		"Risk.severity":             "how bad",
		"Risk.sources":              "how many sources gave the signal",
		"Factor.factor":             "the name of one part of the score",
		"Factor.points":             "what it added or took away",
		"Control.mechanism":         "which control it is",
		"Control.strength":          "how hard it is to get around, from 0 to 4",
		"Part.type":                 "which kind of part",
		"Part.name":                 "the part's name, at most 200 plain characters",
		"Part.scope":                "who the part applies to",
		"Part.plugin":               "which plugin brought it",
		"Part.tools":                "which tools it may call, by name; never a call's arguments",
		"Part.flags":                "which risky settings are on, from a short list",
		"Isolation.level":           "how far it is walled off, from 1 to 5",
		"Isolation.source":          "the repo that says so, as host and path",
		"Setup.repo":                "which repo, as host and path",
		"Setup.client":              "which tool the setup is for, by its signature id",
		"Setup.parts":               "what the setup holds, by type and name",
		"Setup.findings":            "how many findings it has",
		"Findings.low":              "a count",
		"Findings.medium":           "a count",
		"Findings.high":             "a count",
		"Findings.critical":         "a count",

		// What changed since the last run. Each value is one a report's agents may
		// hold, checked the same way.
		"Report.changes":          "what is new, gone or changed since the last run",
		"Changes.status":          "whether runs were compared, from a short list",
		"Changes.since":           "when the run was that this one is compared with",
		"Changes.oldest":          "that a source is compared with an earlier run than that, so nobody reads the comparison as fresher than it is",
		"Changes.other_version":   "that another version made the last run, so a difference may come from the program",
		"Changes.new":             "which agents of the report are new, by id",
		"Changes.changed":         "which agents of the report changed",
		"Changes.gone":            "which agents are not in the report any more",
		"Changes.not_checked":     "how many agents could not be compared, so missing data never reads as clean",
		"Changes.first_read":      "how many agents come from where no run had looked, so they do not read as new",
		"ChangedAgent.id":         "which agent of the report it is",
		"ChangedAgent.facts":      "what changed of it",
		"ChangedFact.fact":        "which fact changed, from a short list",
		"ChangedFact.was":         "the owner, band or stage of the last run",
		"ChangedFact.now":         "the owner, band or stage of this run",
		"ChangedFact.added":       "the names of tools, servers, scopes and sources that came, as the agent's own fields have them",
		"ChangedFact.removed":     "the names that went",
		"GoneAgent.id":            "the id it had in earlier reports",
		"GoneAgent.name":          "what it was called; at most 200 plain characters",
		"GoneAgent.agent_type":    "agent field, from the list of types",
		"GoneAgent.owner":         "who to ask about it: an address, or an account name where only that was known",
		"GoneAgent.devices":       "which machines it was on, by device name",
		"GoneAgent.repo":          "which repo it was in, as host and path",
		"GoneAgent.band":          "how risky it was, as low, medium or high",
		"GoneAgent.sources":       "which connectors listed it, and list it no more",
		"GoneAgent.last_seen":     "when it was last seen",
		"NotCompared.source":      "which connector left it open",
		"NotCompared.why":         "why, from a short list",
		"NotCompared.agents":      "a count of agents",
		"NotCompared.changes":     "a count of agents",
		"FirstRead.source":        "which connector was read there for the first time",
		"FirstRead.other_version": "that a run of another version had read it, so nobody takes these agents for new",
		"FirstRead.agents":        "a count of agents",
	}

	seen := map[string]bool{}
	for _, typ := range []reflect.Type{reflect.TypeOf(Observation{}), reflect.TypeOf(Report{}),
		reflect.TypeOf(Tool{}), reflect.TypeOf(Run{}), reflect.TypeOf(SourceEntry{}), reflect.TypeOf(Recommendation{}), reflect.TypeOf(Agent{}),
		reflect.TypeOf(Owner{}), reflect.TypeOf(Touch{}), reflect.TypeOf(Risk{}), reflect.TypeOf(Factor{}), reflect.TypeOf(Control{}),
		reflect.TypeOf(Part{}), reflect.TypeOf(Isolation{}), reflect.TypeOf(Setup{}), reflect.TypeOf(Findings{}),
		reflect.TypeOf(Changes{}), reflect.TypeOf(ChangedAgent{}), reflect.TypeOf(ChangedFact{}), reflect.TypeOf(GoneAgent{}),
		reflect.TypeOf(NotCompared{}), reflect.TypeOf(FirstRead{})} {
		for i := 0; i < typ.NumField(); i++ {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			seen[typ.Name()+"."+name] = true
		}
	}
	for kind, fields := range evidenceSchema {
		for _, f := range fields {
			seen[kind+"."+f.name] = true
		}
	}
	for kind, fields := range evidenceSchemaV2 {
		for _, f := range fields {
			seen[kind+"."+f.name] = true
		}
	}
	for kind, fields := range attributeSchema {
		for _, f := range fields {
			seen["attributes."+kind+"."+f.name] = true
		}
	}
	for field := range seen {
		assertNotEmpty(t, justified[field], "%s has no justification: say here why the evidence line needs it, or leave it out", field)
	}
	for field := range justified {
		assertTrue(t, seen[field], "%s is justified here but no longer exists", field)
	}
}

// No value the schema reads gets into a Refusal, because a refusal is sent
// back and stored on the coverage record. The reasons are constants.
func TestRefusal_HoldsNoValueItRead(t *testing.T) {
	marker := "MARKERVALUEMARKERVALUE"
	o := goodObservation()
	o["name"] = "bad\n" + marker
	o["evidence"] = map[string]any{"kind": marker}
	_, refused := ParseReport(reportBody(t, o), testNow)
	b, err := json.Marshal(refused)
	requireNoError(t, err)
	assertNotContains(t, string(b), marker)
}
