package report

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
)

// pageParts are the pieces of report.html the tests read: the policy, the one
// style, the embedded data and the one script.
type pageParts struct {
	policy, style, data, script string
}

var (
	policyRe = regexp.MustCompile(`<meta http-equiv="Content-Security-Policy" content="([^"]*)">`)
	styleRe  = regexp.MustCompile(`(?s)<style>(.*?)</style>`)
	dataRe   = regexp.MustCompile(`(?s)<script type="application/json" id="report-data">(.*?)</script>`)
	scriptRe = regexp.MustCompile(`(?s)<script>(.*?)</script>`)
)

func splitPage(t *testing.T, page []byte) pageParts {
	t.Helper()
	one := func(re *regexp.Regexp, what string) string {
		t.Helper()
		m := re.FindAllSubmatch(page, -1)
		if len(m) != 1 {
			t.Fatalf("the page has %d %s, want 1", len(m), what)
		}
		return string(m[0][1])
	}
	return pageParts{
		policy: one(policyRe, "policies"),
		style:  one(styleRe, "styles"),
		data:   one(dataRe, "data blocks"),
		script: one(scriptRe, "scripts"),
	}
}

// embedded is the data block, decoded.
type embedded struct {
	Page   pageData       `json:"page"`
	Report *schema.Report `json:"report"`
}

func decodeData(t *testing.T, data string) embedded {
	t.Helper()
	var e embedded
	if err := json.Unmarshal([]byte(data), &e); err != nil {
		t.Fatalf("the data block is not JSON: %v", err)
	}
	return e
}

// planted are values a hostile source could put in a name or a path.
var planted = []string{
	`</script><script>alert(1)</script>`,
	`<img src=x onerror=alert(2)>`,
	"line\u2028sep\u2029para",
	`a & b <!-- c`,
	`</SCRIPT ><svg onload=alert(3)>`,
}

func TestHTML_PlantedValuesStayData(t *testing.T) {
	for _, v := range planted {
		r := sampleReport()
		r.Agents[0].Name = v
		r.Observations[1].Person = v
		page, err := HTML(r, Page{RunBy: v, Sources: map[string]PageSource{"code": {Name: v, Where: v}}})
		if err != nil {
			t.Fatal(err)
		}
		if n := bytes.Count(bytes.ToLower(page), []byte("<script")); n != 2 {
			t.Errorf("%q: the page has %d script tags, want 2", v, n)
		}
		// The words may stay, as text in the data; the markup may not.
		for _, bad := range []string{"<img", "<svg", "<script>alert"} {
			if bytes.Contains(bytes.ToLower(page), []byte(strings.ToLower(bad))) &&
				!bytes.Contains(bytes.ToLower([]byte(splitPage(t, page).script)), []byte(strings.ToLower(bad))) {
				t.Errorf("%q: the page holds %q outside its own script", v, bad)
			}
		}
		p := splitPage(t, page)
		for _, raw := range []string{"<", ">", "&", "\u2028", "\u2029"} {
			if strings.Contains(p.data, raw) {
				t.Errorf("%q: the data block holds a raw %q", v, raw)
			}
		}
		e := decodeData(t, p.data)
		if got := e.Report.Agents[0].Name; got != v {
			t.Errorf("the name reads back as %q, want %q", got, v)
		}
		if e.Page.RunBy != v || e.Page.Sources["code"].Name != v {
			t.Errorf("the page data reads back as %+v", e.Page)
		}
	}
}

func TestHTML_PolicyAllowsOnlyTheInlineCode(t *testing.T) {
	page, err := HTML(sampleReport(), Page{})
	if err != nil {
		t.Fatal(err)
	}
	p := splitPage(t, page)
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	want := "default-src 'none'; script-src " + hash(p.script) + "; style-src " + hash(p.style) +
		"; img-src data:; base-uri 'none'; form-action 'none'"
	if p.policy != want {
		t.Errorf("policy\n got %s\nwant %s", p.policy, want)
	}
	// Nothing outside the data names a place to fetch: no address, no
	// attribute that loads, no import. The script draws text, not markup,
	// and keeps nothing in the browser.
	shell := strings.Replace(string(page), p.data, "", 1)
	// The SVG namespace names no place to fetch: it is how the script makes
	// its icons.
	shell = strings.ReplaceAll(shell, `'http://www.w3.org/2000/svg'`, "")
	for _, bad := range []string{"http:", "https:", "//fonts", "@import", "url(", " src=", "fetch(", "XMLHttpRequest", "WebSocket", "sendBeacon", "innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "localStorage", "sessionStorage", "indexedDB", "document.cookie", "window.open", "postMessage", "EventSource"} {
		if strings.Contains(shell, bad) {
			t.Errorf("the page holds %q", bad)
		}
	}
	if !strings.Contains(shell, `<link rel="icon" href="data:,">`) {
		t.Error("the page has no empty icon, so a browser may ask for one")
	}
}

func TestHTML_PageData(t *testing.T) {
	r := sampleReport()
	r.Observations = append(r.Observations, schema.Observation{
		SchemaVersion: "2", Kind: schema.KindDevice, Collector: "discover", Source: "device:ws-0142",
		ObservedAt: "2026-12-15T09:00:00Z", Confidence: 100, Connector: "endpoint", Role: schema.RoleFound,
		Evidence:   schema.Evidence{"kind": "file", "path": "/etc/os-release"},
		Attributes: schema.Attributes{"device": "ws-0142", "os": "linux"},
		Keys:       []string{"device-name:ws-0142"},
	})
	page, err := HTML(r, Page{
		Took:  41500 * time.Millisecond,
		RunBy: "dana@corp.test",
		Push:  &PagePush{To: "console.corp.test", Outcome: PushSending},
		Sources: map[string]PageSource{
			"okta":          {Name: "Okta", Origin: "env", Where: "acme.okta.com", Took: 3 * time.Second, Timed: true},
			"opentelemetry": {Name: "OpenTelemetry", Counts: []connector.Count{{What: "spans read", N: 1200}, {What: "spans not recognized", N: 0}}, Standing: []string{"log-only-tools"}},
			"slack":         {Name: "Slack", LeftOut: "left out with --skip"},
		},
		Names:          map[string]string{"claude-code": "Claude Code"},
		BlockingEvents: map[string][]string{"claude-code": {"PreToolUse"}},
		DeviceAliases:  map[string][]string{r.Agents[0].ID: {"sam-s-macbook-pro"}},
		Apps:           []PageApp{{Name: "Claude desktop app", Servers: []string{"crm"}}, {Name: "WorkBuddy", Listed: true}},
		Setups:         []PageSetup{{Repo: "github.com/acme/shop", Client: "claude", Files: map[string]int{"skill": 2}, Servers: []string{"docs"}, Unread: true}},
		SetupsNoName:   2,
	})
	if err != nil {
		t.Fatal(err)
	}
	e := decodeData(t, splitPage(t, page).data)
	got := e.Page
	if got.Version != PageVersion || got.Ms == nil || *got.Ms != 41500 {
		t.Errorf("version %q, ms %v", got.Version, got.Ms)
	}
	if got.Machine != "ws-0142" || got.RunBy != "dana@corp.test" || got.Org != "corp.test" {
		t.Errorf("machine %q, run_by %q, org %q", got.Machine, got.RunBy, got.Org)
	}
	if got.Push == nil || got.Push.To != "console.corp.test" || got.Push.Outcome != PushSending {
		t.Errorf("push %+v", got.Push)
	}
	okta := got.Sources["okta"]
	if okta.Name != "Okta" || okta.Origin != "env" || okta.Where != "acme.okta.com" || okta.Ms == nil || *okta.Ms != 3000 {
		t.Errorf("okta %+v", okta)
	}
	if len(okta.Counts) != 0 || !slices.Equal(got.Sources["opentelemetry"].Counts, []connector.Count{{What: "spans read", N: 1200}, {What: "spans not recognized", N: 0}}) {
		t.Errorf("counts %+v and %+v", okta.Counts, got.Sources["opentelemetry"].Counts)
	}
	if never := got.Sources["opentelemetry"].Standing; len(okta.Standing) != 0 || !slices.Equal(never, []string{"log-only-tools"}) {
		t.Errorf("gaps that stand in every run: %v and %v", okta.Standing, never)
	}
	if okta.LeftOut != "" || got.Sources["slack"].LeftOut != "left out with --skip" {
		t.Errorf("left out: okta %q, slack %q", okta.LeftOut, got.Sources["slack"].LeftOut)
	}
	if got.Names["claude-code"] != "Claude Code" {
		t.Errorf("names %v", got.Names)
	}
	if !slices.Equal(got.BlockingEvents["claude-code"], []string{"PreToolUse"}) {
		t.Errorf("blocking events %v", got.BlockingEvents)
	}
	if !slices.Equal(got.Aliases[r.Agents[0].ID], []string{"sam-s-macbook-pro"}) {
		t.Errorf("other machine names %v", got.Aliases)
	}
	if want := []PageApp{{Name: "Claude desktop app", Servers: []string{"crm"}}, {Name: "WorkBuddy", Listed: true}}; !reflect.DeepEqual(got.Apps, want) {
		t.Errorf("apps %+v, want %+v", got.Apps, want)
	}
	if want := []PageSetup{{Repo: "github.com/acme/shop", Client: "claude", Files: map[string]int{"skill": 2}, Servers: []string{"docs"}, Unread: true}}; !reflect.DeepEqual(got.Setups, want) || got.SetupsNoName != 2 {
		t.Errorf("setups %+v, want %+v, %d of no name", got.Setups, want, got.SetupsNoName)
	}
	// Members and unlisted point into the embedded, sorted observations.
	obs := e.Report.Observations
	if len(got.Members) != len(e.Report.Agents) {
		t.Fatalf("%d member lists for %d agents", len(got.Members), len(e.Report.Agents))
	}
	for i, a := range e.Report.Agents {
		if len(got.Members[i]) != len(a.Observations) {
			t.Fatalf("agent %s: %d members, want %d", a.ID, len(got.Members[i]), len(a.Observations))
		}
		for _, m := range got.Members[i] {
			if obs[m].Name != a.Name {
				t.Errorf("agent %s lists observation %d, %q", a.ID, m, obs[m].Name)
			}
		}
	}
	if len(got.Unlisted) != 1 || obs[got.Unlisted[0]].Name != "Helper" {
		t.Errorf("unlisted %v", got.Unlisted)
	}
}

func TestHTML_NoMachineNoOrg(t *testing.T) {
	page, err := HTML(sampleReport(), Page{RunBy: "dana"})
	if err != nil {
		t.Fatal(err)
	}
	got := decodeData(t, splitPage(t, page).data).Page
	if got.Machine != "" || got.Org != "" || got.Ms != nil || got.Push != nil {
		t.Errorf("page %+v: no machine was scanned, run_by is no address and nothing was timed or pushed", got)
	}
	if got.Unlisted == nil || got.Members == nil {
		t.Error("members and unlisted must be lists, never null")
	}
}

func TestHTML_SameInputSameBytes(t *testing.T) {
	p := Page{RunBy: "dana@corp.test", Names: map[string]string{"b": "B", "a": "A"},
		Sources: map[string]PageSource{"x": {Name: "X"}, "y": {Name: "Y"}}}
	one, err := HTML(sampleReport(), p)
	if err != nil {
		t.Fatal(err)
	}
	two, err := HTML(sampleReport(), p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(one, two) {
		t.Error("the same report and page gave different bytes")
	}
}

func TestHTML_EmbedsTheJSONReport(t *testing.T) {
	r := sampleReport()
	page, err := HTML(r, Page{})
	if err != nil {
		t.Fatal(err)
	}
	var e struct {
		Report json.RawMessage `json:"report"`
	}
	if err := json.Unmarshal([]byte(splitPage(t, page).data), &e); err != nil {
		t.Fatal(err)
	}
	want, err := JSON(r)
	if err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, want); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(e.Report, compact.Bytes()) {
		t.Error("the embedded report is not report.json's report")
	}
}

func TestHTML_NilReport(t *testing.T) {
	if _, err := HTML(nil, Page{}); err == nil {
		t.Error("no error for a nil report")
	}
}

// A browser hashes the text it parsed, where every line end is a line feed.
// The page must hold no carriage return, or its hashes would not match.
func TestHTML_LineFeedsOnly(t *testing.T) {
	page, err := HTML(&schema.Report{SchemaVersion: "2"}, Page{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(string(page), '\r') {
		t.Error("the page holds a carriage return")
	}
	if got := lineFeeds("a\r\nb\rc\nd"); got != "a\nb\nc\nd" {
		t.Errorf("lineFeeds = %q", got)
	}
}
