package pseudonym

import (
	"fmt"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

// The answers here have the form that each vendor's API documents.
func TestHear(t *testing.T) {
	for _, c := range []struct {
		name, body string
		// gone are texts with a name in them, and stay ones without.
		gone, stay []string
	}{
		{"a directory's users", `{"value":[{"id":"b2000000-0000-4000-8000-000000000001","displayName":"Dana Moreau","givenName":"Dana","surname":"Moreau",` +
			`"userPrincipalName":"dmo@corp.test","mail":"dana@corp.test"}],"@odata.nextLink":"https://graph.example.test/v1.0/users?$skiptoken=X"}`,
			[]string{"Moreau's helper", "danaBot", "ask dmo", "dana.moreau"}, []string{"value", "users"}},
		{"a mail user", `{"primaryEmail":"sam@corp.test","name":{"givenName":"Sam","familyName":"Whitlock","fullName":"Sam Whitlock"}}`,
			[]string{"Whitlock desk", "swhitlock"}, []string{"primary desk"}},
		{"a sign-in log", `[{"actor":{"type":"User","alternateId":"zoe@corp.test","displayName":"Zoe Quill"},"target":[{"type":"AppInstance","alternateId":"Ledger","displayName":"Ledger"}]}]`,
			[]string{"quill-agent"}, []string{"Ledger agent"}},
		{"a chat member", `{"ok":true,"user":{"id":"U1","name":"dizzy","is_bot":false,"real_name":"Priya Nair","profile":{"email":"priya@corp.test","display_name":"dizzy"}}}`,
			[]string{"dizzy-bot", "nair helper"}, nil},
		{"a chat bot", `{"ok":true,"user":{"id":"U2","name":"Ledgerly","is_bot":true,"real_name":"Ledgerly","profile":{"bot_id":"B1","real_name":"Ledgerly"}}}`,
			nil, []string{"Ledgerly"}},
		{"who has a repo", `{"owner":{"login":"okafor","type":"User"},"org":{"login":"ledgerco","type":"Organization"}}`,
			[]string{"okafor-tools"}, []string{"ledgerco tools"}},
		{"a machine", `{"hosts":[{"id":201,"hostname":"build-07","computer_name":"Build 07","hardware_serial":"C02ABC123DEF","uuid":"4F1D2C3B-5A6E-4D7C-9B8A-1E2F3A4B5C6D"}]}`,
			[]string{"on build-07", "C02ABC123DEF"}, []string{"201"}},
		{"an app", `{"displayName":"Ledger Helper","appId":"08ad6f98-a4f8-4635-bb8d-f1a3044760f0"}`,
			nil, []string{"Ledger Helper", "08ad6f98-a4f8-4635-bb8d-f1a3044760f0"}},
		{"a mailbox of a team", `{"mail":"support.desk@corp.test","displayName":"Support Desk"}`, nil, []string{"Support desk agent"}},
		{"a program's account", `{"email":"batch@acme-prod.iam.gserviceaccount.com","name":"Ledger Batch"}`, nil, []string{"Ledger Batch"}},
		{"who made something", `{"name":"Ledger","createdBy":{"user":{"id":"u1","displayName":"Zoe Quill"}},"lastModifiedBy":{"name":"Kim Okafor"},"owner":{"name":"Platform Team"}}`,
			[]string{"zquill", "Okafor's flow"}, []string{"Ledger", "Platform team agent"}},
		{"a person and an address in one text", `{"creator":"Zoe Quill \u003czq@corp.test\u003e","homeProject":{"name":"Kim Okafor <ko@corp.test>"},"note":"Ledger agent of <x>"}`,
			[]string{"zoe-quill", "kokafor", "ask zq"}, []string{"Ledger agent"}},
		{"who made it, in a word", `[{"name":"Ledger","createdBy":"Zoe Quill"},{"name":"Books","created_by":"kokafor"},{"name":"Stock","createdBy":"4f1d2c3b-5a6e-4d7c-9b8a-1e2f3a4b5c6d"}]`,
			[]string{"zquill", "kokafor-bot"}, []string{"Ledger", "Books", "4f1d2c3b-5a6e-4d7c-9b8a-1e2f3a4b5c6d"}},
		{"who has it, in a tag", `{"tags":[{"key":"Owner","value":"zoe.quill"},{"Key":"team","Value":"ledgerly"},{"key":"corp.test/created-by","value":"kokafor"}],` +
			`"labels":{"owner":"mira-vance","maintainer":"platform-team","app":"stockly"},"env":[{"name":"LOG_LEVEL","value":"verbosely"},{"name":"USERNAME","value":"tarquin"}]}`,
			[]string{"zoe-quill-bot", "zquill", "kokafor-bot", "miraVance", "tarquin's bot"}, []string{"ledgerly", "platform-team bot", "stockly", "verbosely"}},
		{"who has it or made it, in ordinary words", `{"tags":[{"key":"owner","value":"Grant Hill"},{"key":"owner","value":"Core Banking"},{"key":"owner","value":"growth-2"}],` +
			`"workflows":[{"createdBy":"April Banks"},{"creator":"rose.waters"}]}`,
			[]string{"Grant Hill bot", "ghill", "April Banks flow", "abanks", "rose.waters"}, []string{"Core Banking assistant", "growth-2 agent", "corebanking"}},
		{"an agent with its maker", `{"data":[{"name":"Zendrift triage","created_by":"kokafor"},{"name":"Vextro","createdBy":"zoe.quill@corp.test","owner":"mira-vance"},` +
			`{"type":"bot","name":"Quillbert","creator":"tarquin.oduya"}]}`,
			[]string{"kokafor", "zquill", "mira's bot", "toduya"}, []string{"Zendrift triage", "zendrift", "Vextro", "Quillbert"}},
		{"an owner with a team's or the company's word", `{"owners":[{"login":"dana-quill-dev"},{"login":"mira-vance_acme"}],` +
			`"tags":[{"key":"owner","value":"zoe-wren-data"},{"key":"Owner","value":"Tarquin Press"},{"key":"Owner","value":"Kim Okafor kim@corp.test"}]}`,
			[]string{"dana-quill-dev helper", "Quill bot", "mvance", "zwren", "tpress", "Tarquin Press bot", "Okafor's bot"}, []string{"dev bot", "acme bot", "data bot", "press kit"}},
		{"several owners in one tag", `{"tags":[{"key":"Owner","value":"Zoe Quill / Data Team"},{"key":"Owner","value":"Mira Vance - Finance; Kim Okafor & Bo Trent"},` +
			`{"key":"Owner","value":"dana.moreau,tarquin.oduya"},{"key":"Owner","value":"Whitlock, Sam"}]}`,
			[]string{"Zoe Quill bot", "zquill", "mvance", "kokafor", "btrent", "dmoreau", "toduya", "swhitlock"}, []string{"data team bot", "Finance helper"}},
		{"an owner written as a path", `{"metadata":{"labels":{"app.kubernetes.io/name":"zendrift","corp.test/owner":"mira-vance","hub.corp.test/username":"kokafor"},` +
			`"annotations":{"backstage.io/owner":"user:default/tarquin.oduya"}},"Tags":[{"Key":"corp:owner","Value":"arn:aws:iam::123456789012:user/ops/zoe.quill"},` +
			`{"Key":"aws:createdBy","Value":"IAMUser:AIDACKCEVSQ6C2EXAMPLE:swhitlock"},{"Key":"CreatedBy","Value":"arn:aws:sts::123456789012:assumed-role/Admin/dmoreau"}]}`,
			[]string{"mvance", "kokafor", "toduya", "zquill", "swhitlock", "dmoreau"},
			[]string{"zendrift", "default bot", "ops bot", "iamuser", "arn:aws:iam::123456789012:role/Admin"}},
		{"what is no person in a person's place", `{"tags":[{"key":"contact","value":"#zendrift-oncall"},{"key":"Owner","value":"Zendrift Labs"},{"key":"owner","value":"@acme/ledger-crew"},` +
			`{"key":"owner","value":"group:default/vextro"},{"key":"owner","value":"https://stockly.example.test/people"}],"labels":{"maintainer":"Bitnami","created-by":"cert-manager"},` +
			`"systemData":{"createdBy":"System Administrator","lastModifiedBy":"Power Virtual Agents"}}`,
			nil, []string{"Zendrift oncall agent", "zendrift/agents", "ledger", "vextro", "stockly", "bitnami/redis", "cert-manager", "Power Virtual Agents bot"}},
		{"what traces hold", `{"attributes":[{"key":"user.name","value":{"stringValue":"tarquin.oduya"}},{"key":"service.name","value":{"stringValue":"stockly"}},` +
			`{"key":"enduser.id","value":{"stringValue":"kokafor"}}],"metadata":{"user.name":"mira.vance","user.full_name":"Zoe Quill","service.name":"zendrift"}}`,
			[]string{"tarquin's bot", "toduya", "kokafor-notes", "mvance", "zquill"}, []string{"stockly", "zendrift"}},
		{"a company's own account", `{"authors":[{"name":"Ledgerly","email":"eng@ledgerly.test"},{"name":"Open Grid Support","email":"help@mail.opengrid.test"},` +
			`{"name":"Mira Vance","email":"mira@vance.test"}],"from":"Stockly Billing <noreply@stockly.test>"}`,
			[]string{"mira's bot", "mvance", "Vance"}, []string{"ledgerly", "Open Grid", "opengrid", "Stockly", "github.com/ledgerly/notes"}},
		{"somebody with a domain of their own", `{"authors":[{"name":"Mira Vance","email":"hello@miravance.test"},{"name":"Zoe Quill","email":"support@zoequill.test"},` +
			`{"name":"Kokafor","email":"me@kokafor.test"},{"name":"Grant Hill","email":"help@granthill.test"}],"from":"Tarquin Oduya <mail@tarquinoduya.test>"}`,
			[]string{"Vance helper", "mvance", "zquill", "Quill's bot", "kokafor-notes", "ghill", "Grant Hill bot", "Oduya notes", "toduya"}, nil},
		{"people with no address", `{"principals":[{"type":"USER","id":"u1","name":"Zoe Quill"},{"@odata.type":"#microsoft.graph.user","displayName":"Kim Okafor"},` +
			`{"@odata.type":"#microsoft.graph.group","displayName":"Ledger Crowd"},{"givenName":"Mirabel"}]}`,
			[]string{"zquill", "Okafor's bot", "mirabel-bot"}, []string{"Ledger crowd"}},
		{"a table by address", `{"members":{"zquill@corp.test":{"role":"admin"},"okafor@corp.test":{"role":"user"}},"list":["mira@corp.test"]}`,
			[]string{"zquill-bot", "okafor-bot", "mira-bot"}, []string{"admin role"}},
		{"a guest", `{"userPrincipalName":"tobias_wren.example#EXT#@corp.test","displayName":"Tobias Wren","mailNickname":"tobias_wren.example#EXT#"}`,
			[]string{"tobias-notes", "twren", "tobias@wren.example"}, nil},
		{"an account from the company's own directory", `{"onPremisesSamAccountName":"dmoreau1","mailNickname":"moreaud","uniqueName":"live.com#mira@corp.test"}`,
			[]string{"dmoreau1", "moreaud's flow", "ask mira"}, nil},
		{"a managed browser", `{"machineName":"LT-0400","annotatedUser":"Zoe Quill","serialNumber":"PF3ABC12","lastActivityTime":"2026-11-09T02:15:00Z"}`,
			[]string{"lt-0400", "Quill's bot", "on pf3abc12"}, nil},
		{"a machine of somebody", `{"displayName":"Zoes Slate","operatingSystem":"Windows","userPrincipalName":"zquill@corp.test","userDisplayName":"Zoe Quill"}`,
			[]string{"Zoes Slate", "quill-agent"}, []string{"Windows"}},
		{"a line for each record", "{\"userEmail\":\"kim@corp.test\"}\n{\"userEmail\":\"lee@corp.test\"}\n",
			[]string{"kimbot", "Lee's flow"}, nil},
		{"text that is no JSON", `<Contact name="x">mira@corp.test</Contact>`, []string{"ask_mira"}, []string{"Contact"}},
		{"half an answer", `{"user":{"login":"okafor","type":"User"},"next":{"login":`, []string{"okafor"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := New()
			r.Hear([]byte(c.body))
			for _, s := range c.gone {
				if got := r.Text(s); got == s {
					t.Errorf("%q stays", s)
				}
			}
			for _, s := range c.stay {
				if got := r.Text(s); got != s {
					t.Errorf("%q turns into %q", s, got)
				}
			}
		})
	}
}

// A word that several people have in their names and that a tenant is called
// after is the company's.
func TestHear_CompanyInNames(t *testing.T) {
	r := New()
	for i, who := range []string{"Dana Moreau", "Sam Whitlock", "Zoe Quill"} {
		r.Hear(fmt.Appendf(nil, `{"mail":"p%d@corp.test","displayName":"%s - Northwind"}`, i, who))
	}
	r.LearnFrom([]schema.Observation{{Source: "saas:northwind.example.test"}})
	if got := r.Text("Northwind helper"); got != "Northwind helper" {
		t.Errorf("the company turns into %q", got)
	}
	if got := r.Text("Whitlock helper"); strings.Contains(got, "Whitlock") {
		t.Errorf("%q still names a person", got)
	}
}

// Nothing of an answer is kept but the names in it.
func TestHear_KeepsNoSecret(t *testing.T) {
	r := New()
	r.Hear([]byte(`{"access_token":"s3cr3t-t0ken-value","user":{"login":"okafor","password":"hunter2hunter2","type":"User"}}`))
	r.Text("x")
	if held := fmt.Sprintf("%+v", r); strings.Contains(held, "t0ken") || strings.Contains(held, "hunter2") || !strings.Contains(held, "okafor") {
		t.Errorf("the Replacer holds %s", held)
	}
}

func TestHear_DeepAnswer(t *testing.T) {
	r := New()
	r.Hear([]byte(strings.Repeat(`{"a":`, 5000) + `{"login":"okafor"}` + strings.Repeat("}", 5000)))
	r.Hear([]byte(strings.Repeat(`[`, 5000)))
	r.Hear(nil)
	if got := r.Text("okafor"); got != "okafor" {
		t.Errorf("read deeper than any answer goes: %q", got)
	}
}
