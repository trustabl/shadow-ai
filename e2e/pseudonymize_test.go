package e2e

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/cli"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/e2e/fakeorg"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/report/pushtest"
	"github.com/trustabl/shadow-ai/schema"
)

// This file is the leak test of --pseudonymize. It runs the command over the
// whole fixture org, a machine and a repo, and looks in everything the run
// wrote, printed and sent for each person, account and machine it was told of.
//
// The names it looks for do not come from the report. They come from what the
// fakes answered and from the files of the machine and the repo, so a source
// that is added later brings its own people and machines, and a field that
// leaks one fails the test.

// renamed plants names in free text: what people call their agents and tools. The
// answers of the sources are changed on their way to the run. Two of the names
// are known from an answer alone, as somebody's family name.
var renamed = map[string]string{
	`"primaryEmail":"sam@corp.test"`:       `"name":{"fullName":"Sam Whitlock"},"primaryEmail":"sam@corp.test"`,
	`"userPrincipalName":"dana@corp.test"`: `"displayName":"Dana Moreau","userPrincipalName":"dana@corp.test"`,
	`"Support desk"`:                       `"Whitlock support desk"`,
	`"Old helper"`:                         `"Helper for moreau"`,
	`"Weekly reports"`:                     `"Dana's weekly reports"`,
	`"Research helper"`:                    `"Omar research helper"`,
	`"Invoice matcher"`:                    `"Invoices (kimbot)"`,
	`"Expense agent"`:                      `"danaExpenses"`,
	`"Expense triage"`:                     `"Expenses of Priya"`,
	`"Customer Service Agent"`:             `"Ask sam@corp.test"`,
	`"create_issue"`:                       `"create_issue_for_lee"`,
	// A name in ordinary words, one with particles, one that stands in a sentence
	// with no space around it, and a serial number.
	`"userPrincipalName":"lee@corp.test"`:                                 `"displayName":"April Lim","userPrincipalName":"lee@corp.test"`,
	`"userPrincipalName":"kim@corp.test"`:                                 `"displayName":"Anne-Marie van der Berg","userPrincipalName":"kim@corp.test"`,
	`"userPrincipalName": "priya_partner.test#EXT#@acme.onmicrosoft.com"`: `"displayName":"王小明","userPrincipalName": "priya_partner.test#EXT#@acme.onmicrosoft.com"`,
	`"Ticket triage"`:          `"April's ticket triage"`,
	`"Sandbox"`:                `"Sandbox of aprillim"`,
	`"HR helper"`:              `"vanderberg HR helper"`,
	`"Invoice reconciler"`:     `"王小明的发票助手"`,
	`"Benefits FAQ (classic)"`: `"Benefits FAQ FIXTURESN0001"`,
}

// joinedUp are the names above that were planted in another spelling than the one
// a source gave.
var joinedUp = []string{"aprillim", "vanderberg"}

// committer is how GitHub writes the address of somebody who hides theirs.
const committer = "48213+tobias-wren@users.noreply.github.com"

// repoPeople are named by the repo alone: who committed to it, lately and long
// ago, and two whom CODEOWNERS has beside the owner of a folder. A subagent there
// is called after each account.
var repoPeople = map[string]string{
	"tobias-wren": "Tobias Wren", "rasmus-vinter": "Rasmus Vinter", "olga-finch": "Olga Finch", "casimir-wojno": "Casimir Wojno",
}

// ordinary are the parts before the @ that are plain words as well. They are
// looked for only as whole addresses.
var ordinary = []string{"discover", "gone"}

// TestPseudonymize_NoNameInAnyOutput is the test --pseudonymize stands on.
func TestPseudonymize_NoNameInAnyOutput(t *testing.T) {
	b := embedded(t)
	now := bundleDay(t, b).AddDate(0, 0, 3)
	fake := fakeorg.Start(t, now)
	names := newNames()
	machine := namedMachine(t)
	repo := namedRepo(t, now)
	names.machine(t, machine)
	for _, v := range joinedUp {
		names.add(name{value: v, from: "a name in another spelling"})
	}
	names.files(t, machine.Root)
	names.files(t, repo)
	for _, dir := range fake.Folders {
		names.files(t, dir)
	}
	names.account(accountOfThisTest(t), "the account that runs this test")
	// What each of the two scans can know on its own, with no source.
	local := map[string]*nameList{"endpoint": newNames(), "code": newNames()}
	local["endpoint"].machine(t, machine)
	local["endpoint"].files(t, machine.Root)
	local["code"].files(t, repo)
	for _, l := range []*nameList{names, local["code"]} {
		l.add(name{value: committer, from: "the address of a committer"})
		for account, person := range repoPeople {
			l.person(person)
			l.add(name{value: account, from: "an account that the repo names"})
		}
	}
	for _, l := range local {
		l.account(accountOfThisTest(t), "the account that runs this test")
	}

	heard := map[string]bool{}
	var mu sync.Mutex
	// Every answer, also of a source that brings its own transport.
	client := fake.Client
	client.Heard = names.hear
	o := org{
		now: now, bundle: b,
		jobs: fake.Jobs, endpoints: fake.Endpoints, hosts: fake.Hosts, client: client, vendors: fake.Vendors,
		machine: machine, repos: []string{repo}, analyzer: namedAnalyzer(t),
		token: collectorToken,
		heard: func(body []byte) []byte {
			for from, to := range renamed {
				if bytes.Contains(body, []byte(from)) {
					body = bytes.ReplaceAll(body, []byte(from), []byte(to))
					mu.Lock()
					heard[from] = true
					mu.Unlock()
				}
			}
			return body
		},
		args: []string{"--format", strings.Join(reportFormats, ","), "--fail-on", "medium"},
	}
	runOver := func(t *testing.T, o org, more ...string) (outcome, []output) {
		t.Helper()
		console := pushtest.New(t, pushtest.Options{
			Tokens: map[string]string{runCollector: collectorToken},
			Now:    func() time.Time { return now },
		})
		o.push = console.URL
		if o.stateDir == "" {
			o.stateDir = t.TempDir()
		}
		o.args = append(slices.Clone(o.args), more...)
		out := discover(t, o)
		// The state folder keeps the real names on purpose: the run joins on
		// them. It never leaves the machine.
		outs := slices.DeleteFunc(runOutputs(t, out, o, console), func(o output) bool {
			return strings.HasPrefix(o.name, "the state folder")
		})
		return out, outs
	}

	plain, plainOuts := runOver(t, o)
	names.ids(plain.report)
	hashes := map[string]string{}
	for _, o := range plain.report.Observations {
		if o.Name == "" {
			continue
		}
		sum := sha256.Sum256([]byte(o.Name))
		v := hex.EncodeToString(sum[:8])
		names.add(name{value: v, from: "the hash of the name " + o.Name})
		if strings.Contains(o.Fingerprint, v) {
			hashes[o.Connector] = v
		}
	}
	for from := range renamed {
		if !heard[from] {
			t.Errorf("no source answered with %s, so what is planted there shows nothing", from)
		}
	}

	// The names are in play: a run without the flag holds them.
	seen := map[string]bool{}
	for _, l := range names.leaks(t, plainOuts) {
		seen[l.name.value] = true
	}
	for _, want := range []string{"dana@corp.test", "sam@corp.test", "lee@corp.test", "priya@corp.test", "omar@corp.test", "hr.owner@corp.test",
		"dana", "lee", "sam", "omar", "priya", "kim", "whitlock", "moreau", "sams-macbook-pro.local", "win-0077", "build-07",
		"april", "aprillim", "vanderberg", "王小明", "fixturesn0001"} {
		if !seen[want] {
			t.Errorf("the run without the flag does not hold %q, so this test shows nothing for it", want)
		}
	}

	for _, source := range []string{"jaeger", "tempo"} {
		if !seen[hashes[source]] {
			t.Errorf("the run without the flag has no agent of %s with a hash of its name, so this test shows nothing for it", source)
		}
	}
	for _, part := range namedParts {
		if !bytes.Contains(readWritten(t, plain.written, ".json"), []byte(part)) {
			t.Errorf("the run without the flag does not name the part %s, so this test shows nothing for it", part)
		}
	}
	if !bytes.Contains(readWritten(t, plain.written, ".html"), []byte(repoServer)) {
		t.Errorf("the page of the run without the flag does not name the MCP server %s, so this test shows nothing for it", repoServer)
	}

	check := func(t *testing.T, names *nameList, outs []output) {
		t.Helper()
		if len(outs) == 0 {
			t.Error("the run left no output to look in")
		}
		for _, l := range names.leaks(t, outs) {
			t.Errorf("%s holds %q (%s): %s", l.where, l.name.value, l.name.from, l.text)
		}
	}

	o.keyring = detecttest.MockKeyring(t)
	o.stateDir = t.TempDir()
	first, outs := runOver(t, o, "--pseudonymize")
	t.Run("no name in any output", func(t *testing.T) { check(t, names, outs) })
	t.Run("the same agents, counts, owners and scores", func(t *testing.T) { sameFindings(t, plain.report, first.report) })
	t.Run("an agent keeps its own words", func(t *testing.T) {
		sameWords(t, names, plain.report, first.report)
		// Also a word that is in no dictionary, and that a person could be called.
		o, before := o, o.heard
		o.stateDir = "" // of its own: the next part reads the newest report of the other
		o.heard = func(body []byte) []byte {
			body = before(body)
			for _, a := range plain.report.Agents {
				called, err := json.Marshal(a.Name)
				if err != nil {
					t.Error(err)
				}
				body = bytes.ReplaceAll(body, called, []byte(strings.TrimSuffix(string(called), `"`)+` Vextrolab"`))
			}
			return body
		}
		plain, _ := runOver(t, o)
		if n := strings.Count(strings.Join(ownWords(plain.report, names.in), "\n"), "Vextrolab"); n < 25 {
			t.Errorf("the word is in the names of %d agents alone, so this test shows little", n)
		}
		r, _ := runOver(t, o, "--pseudonymize")
		sameWords(t, names, plain.report, r.report)
	})
	t.Run("one stand-in for each person and machine", func(t *testing.T) { sameStandIns(t, plain.report, first.report) })
	t.Run("every output says so", func(t *testing.T) { saysPseudonymized(t, first) })
	t.Run("the key is in no output", func(t *testing.T) { noKey(t, o, outs) })

	t.Run("what a coding agent is told", func(t *testing.T) {
		calls := []string{mcpCall("get_report_summary", `{}`), mcpCall("list_report_sources", `{}`), mcpCall("list_report_agents", `{"limit":50}`)}
		for _, a := range first.report.Agents {
			calls = append(calls, mcpCall("get_report_agent", `{"id":"`+a.ID+`"}`))
		}
		answers := make([]any, len(calls))
		for i := range answers {
			answers[i] = new(json.RawMessage)
		}
		askMCP(t, o, calls, answers...)
		var outs []output
		for i, a := range answers {
			outs = append(outs, output{fmt.Sprintf("mcp: answer %d.json", i+1), *a.(*json.RawMessage)})
		}
		check(t, names, outs)
	})
	t.Run("the same stand-ins in the next run", func(t *testing.T) {
		next, outs := runOver(t, o, "--pseudonymize")
		check(t, names, outs)
		if !bytes.Equal(apartFromChanges(t, first), apartFromChanges(t, next)) {
			t.Error("two runs over the same org with the same key wrote different reports")
		}
	})
	t.Run("what changed since the last run", func(t *testing.T) {
		o, before := o, o.heard
		o.stateDir = t.TempDir()
		runOver(t, o) // with the real names, as the state keeps them
		// Agents go that have a person's name in their own, a person who owns them, or
		// that person's machine. One gets another owner, and one another tool.
		lost := without("Dana's weekly reports", "Sandbox of aprillim", "Whitlock support desk", "Helper for moreau",
			"Expenses of Priya", "danaExpenses", "WIN-0077")
		o.heard = func(body []byte) []byte {
			body = lost(before(body))
			body = bytes.ReplaceAll(body, []byte(`"user_email":"Dana@corp.test"`), []byte(`"user_email":"priya@corp.test"`))
			return bytes.ReplaceAll(body, []byte("create_issue_for_lee"), []byte("create_issue_for_kim"))
		}
		masked := o
		masked.stateDir = copyTree(t, o.stateDir)
		plain, _ := runOver(t, o)
		r, outs := runOver(t, masked, "--pseudonymize")
		check(t, names, outs)
		check(t, names, []output{{"the changes block.json", changesOf(t, r)}})

		// What was left out is in play, and it is the same news.
		was, is := plain.report.Changes, r.report.Changes
		text := string(changesOf(t, plain))
		for _, want := range []string{"Dana's weekly reports", "Whitlock support desk", "Helper for moreau", "Expenses of Priya",
			"danaExpenses", "dana@corp.test", "omar@corp.test", "priya@corp.test", "win-0077", "create_issue_for_lee", "create_issue_for_kim"} {
			if !strings.Contains(text, want) {
				t.Errorf("without the flag the block does not hold %q, so this test shows nothing for it", want)
			}
		}
		if !strings.Contains(plain.summary, "  Gone: ") || !strings.Contains(plain.summary, "Whitlock support desk") || !strings.Contains(plain.summary, "owner is now priya@corp.test, was dana@corp.test") {
			t.Errorf("without the flag the summary does not name them:\n%s", plain.summary)
		}
		owners := func(c *schema.Changes) (n int) {
			for _, a := range c.Changed {
				n += len(slices.DeleteFunc(slices.Clone(a.Facts), func(f schema.ChangedFact) bool { return f.Fact != schema.FactOwner }))
			}
			return n
		}
		if len(was.Gone) < 5 || len(was.Changed) < 2 || owners(was) == 0 || len(is.Gone) != len(was.Gone) || len(is.Changed) != len(was.Changed) ||
			owners(is) != owners(was) || len(is.New) != len(was.New) || !slices.Equal(is.NotChecked, was.NotChecked) {
			t.Errorf("with stand-ins %d new, %d changed (%d owners), %d gone; with the names %d, %d (%d), %d",
				len(is.New), len(is.Changed), owners(is), len(is.Gone), len(was.New), len(was.Changed), owners(was), len(was.Gone))
		}
	})
	t.Run("schema version 1", func(t *testing.T) {
		_, outs := runOver(t, o, "--pseudonymize", "--schema", "1")
		check(t, names, outs)
	})
	t.Run("the code and endpoint commands", func(t *testing.T) {
		plain := local["code"].leaks(t, command(t, o, "code", "--repo", repo))
		for account := range repoPeople {
			if !slices.ContainsFunc(plain, func(l leak) bool { return l.name.value == account }) {
				t.Errorf("code without the flag does not hold %s, so this test shows nothing for it", account)
			}
		}
		for _, args := range [][]string{
			{"code", "--repo", repo, "--pseudonymize"},
			{"endpoint", "--pseudonymize", "--person", "dana@corp.test"},
			{"endpoint", "--pseudonymize", "--person-domain", "corp.test", "--schema", "1"},
			{"endpoint", "--pseudonymize", "--machine", "sam-s-macbook-pro"},
		} {
			t.Run(strings.Join(slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == repo }), " "), func(t *testing.T) {
				outs := command(t, o, args...)
				check(t, local[args[0]], outs)
				r, refused := schema.ParseReport(outs[0].data, now)
				if len(refused) > 0 || r == nil {
					t.Fatalf("the report does not read back: %+v", refused)
				}
				if r.SchemaVersion == schema.Version2 && (r.Run == nil || !r.Run.Pseudonymized) {
					t.Error("the report does not say that it is pseudonymized")
				}
			})
		}
	})
	// Last: it breaks the keychain of every test after it.
	t.Run("with no keychain", func(t *testing.T) {
		o := o
		o.keyring = detecttest.BrokenKeyring(t, errors.New("no keychain"))
		o.stateDir = t.TempDir()
		one, outs := runOver(t, o, "--pseudonymize")
		check(t, names, outs)
		noKey(t, o, outs)
		two, _ := runOver(t, o, "--pseudonymize")
		a, b := apartFromChanges(t, one), apartFromChanges(t, two)
		if !bytes.Equal(a, b) {
			t.Error("with no keychain, two runs with one state folder wrote different reports")
		}
		if bytes.Equal(a, apartFromChanges(t, first)) {
			t.Error("another key gave the same stand-ins")
		}
	})
}

// apartFromChanges is the JSON report without what changed since the last run, which
// is another thing in the first run than in the next.
func apartFromChanges(t *testing.T, out outcome) []byte {
	t.Helper()
	var doc map[string]json.RawMessage
	decodeWritten(t, out.written, ".json", &doc)
	if doc["changes"] == nil {
		t.Fatal("the report has no changes block")
	}
	delete(doc, "changes")
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func changesOf(t *testing.T, out outcome) []byte {
	t.Helper()
	var doc struct {
		Changes json.RawMessage `json:"changes"`
	}
	decodeWritten(t, out.written, ".json", &doc)
	return doc.Changes
}

// command runs a subcommand with a push and gives its stdout, its stderr and
// what it pushed.
func command(t *testing.T, o org, args ...string) []output {
	t.Helper()
	hermeticGit(t)
	collector := map[string]string{"code": "discover", "endpoint": "discover-endpoint"}[args[0]]
	console := pushtest.New(t, pushtest.Options{
		Tokens: map[string]string{collector: collectorToken},
		Now:    func() time.Time { return o.now },
	})
	t.Setenv("TRUSTABL_COLLECTOR_TOKEN", collectorToken)
	args = append(args, "--push", console.URL, "--state-dir", o.stateDir)
	var stdout, stderr bytes.Buffer
	env := *o.machine
	exit := cli.RunWith(args, &stdout, &stderr, cli.Hooks{
		Now:      func() time.Time { return o.now },
		Machine:  detecttest.Machine{}.Machine,
		Keyring:  func(bool) detect.Keyring { return o.keyring },
		Endpoint: func() (endpoint.Env, error) { return env, nil },
		Analyzer: o.analyzer, Sleep: noSleep,
	})
	// 5 is a machine that was not read in full, as the fixture never is.
	if exit != 0 && exit != 5 {
		t.Fatalf("%s: exit code %d\nstderr:\n%s", strings.Join(args, " "), exit, stderr.String())
	}
	outs := []output{{args[0] + ": stdout.json", stdout.Bytes()}, {args[0] + ": stderr", stderr.Bytes()}}
	reqs := console.Requests()
	if len(reqs) == 0 {
		t.Errorf("%s pushed nothing to look in", args[0])
	}
	for i, req := range reqs {
		outs = append(outs, output{fmt.Sprintf("%s: push request %d", args[0], i+1), req.Body})
	}
	return outs
}

// listener lets heard see, and change, every answer that passes through it.
type listener struct {
	next  http.RoundTripper
	heard func(body []byte) []byte
}

func (l listener) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := l.next.RoundTrip(req)
	if err != nil {
		return res, err
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		return nil, err
	}
	body = l.heard(body)
	res.Body = io.NopCloser(bytes.NewReader(body))
	res.ContentLength = int64(len(body))
	res.Header.Del("Content-Length")
	return res, nil
}

// name is one name no output may hold, and where the test learned it.
type name struct {
	value, from string
	// word is a short name: it counts where it stands as a word of its own,
	// as in "Dana's bot", ask_dana or danaHelper, and not inside another word.
	word bool
}

// leak is a name found in an output.
type leak struct {
	name        name
	where, text string
}

type nameList struct {
	mu   sync.Mutex
	list map[string]name
}

func newNames() *nameList { return &nameList{list: map[string]name{}} }

func (n *nameList) add(v name) {
	v.value = strings.ToLower(strings.TrimSpace(v.value))
	if len(v.value) < 2 || slices.Contains(ordinary, v.value) {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.list[v.value]; !ok {
		n.list[v.value] = v
	}
}

var addressIn = regexp.MustCompile(`(?i)[a-z0-9][a-z0-9._%+'-]*@[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z]{2,}`)

// address adds an address and the name before its @.
func (n *nameList) address(a, from string) {
	n.add(name{value: a, from: from})
	local, _, _ := strings.Cut(a, "@")
	n.account(local, from)
}

// account adds the name of an account, or of its home folder.
func (n *nameList) account(a, from string) {
	n.add(name{value: a, from: from, word: !strings.ContainsAny(a, ".-_") && len(a) < 8})
}

// person adds a person's own name, whole and word by word.
func (n *nameList) person(p string) {
	const from = "a person's name a source gave"
	n.add(name{value: p, from: from})
	for _, w := range strings.Fields(p) {
		n.account(w, from)
	}
}

// machineName adds a machine's name, and the name before its domain.
func (n *nameList) machineName(m, from string) {
	n.add(name{value: m, from: from})
	if first, _, ok := strings.Cut(m, "."); ok {
		n.add(name{value: first, from: from})
	}
}

// secretID adds an id and what a report could hold in place of it: its hash.
func (n *nameList) secretID(id, from string) {
	n.add(name{value: id, from: from})
	for _, v := range []string{id, strings.ToUpper(id), strings.ToLower(id)} {
		sum := sha256.Sum256([]byte(v))
		n.add(name{value: hex.EncodeToString(sum[:]), from: from + ", its hash"})
	}
}

// The fields that name a person or a machine in the answers of the sources,
// in lower case with no underscore.
var (
	accountFields = []string{"userid", "username", "login", "ssouserid", "samaccountname"}
	machineFields = []string{"hostname", "computername", "machinename", "machine"}
	serialFields  = []string{"hardwareserial", "serial", "serialnumber", "hardwareuuid", "virtualdeviceid"}
	mailFields    = []string{"mail", "email", "primaryemail", "useremail", "userprincipalname"}
	personFields  = []string{"fullname", "givenname", "familyname", "firstname", "lastname", "realname"}
	// idFields are the ids of the person or machine a record is about.
	idFields = []string{"id", "uuid", "browserpermanentid", "affiliateddeviceid", "profilepermanentid"}
)

// hear takes the names out of one answer of a source.
func (n *nameList) hear(body []byte) {
	for _, a := range addressIn.FindAll(body, -1) {
		n.address(string(a), "an address a source gave")
	}
	var v any
	if json.Unmarshal(body, &v) != nil {
		return
	}
	n.walk(v)
}

func (n *nameList) walk(v any) {
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			n.walk(e)
		}
	case map[string]any:
		person, machine := false, false
		ids := map[string]string{}
		display := ""
		for k, e := range v {
			n.walk(e)
			s, ok := e.(string)
			if !ok || s == "" || strings.Contains(s, planted) {
				continue
			}
			switch k := strings.ReplaceAll(strings.ToLower(k), "_", ""); {
			case slices.Contains(accountFields, k):
				n.account(s, "the "+k+" a source gave")
			case slices.Contains(machineFields, k):
				machine = true
				n.machineName(s, "the "+k+" a source gave")
			case slices.Contains(serialFields, k):
				machine = true
				n.secretID(s, "the "+k+" a source gave")
			case slices.Contains(mailFields, k):
				person = true
			case slices.Contains(personFields, k):
				n.person(s)
			case k == "displayname":
				display = s
			case slices.Contains(idFields, k):
				ids[k] = s
			}
		}
		if person && display != "" {
			n.person(display)
		}
		if person || machine {
			for k, id := range ids {
				// A short id, such as 201, cannot be told from a count: the
				// keys of the plain report hold it (ids).
				if len(id) >= 6 {
					n.secretID(id, "the "+k+" of a person or machine")
				}
			}
		}
	}
}

// machine adds the accounts, home folders and name of the machine.
func (n *nameList) machine(t *testing.T, env *endpoint.Env) {
	t.Helper()
	n.machineName(env.Hostname, "this machine's name")
	n.account(env.Current.Account, "the account that ran the scan")
	homes, err := os.ReadDir(filepath.Join(env.Root, "Users"))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range homes {
		n.account(h.Name(), "a home folder of this machine")
	}
}

// machineIn finds the attributes that name a machine in a Collector's files.
var machineIn = regexp.MustCompile(`"key":"host\.(name|id)","value":\{"stringValue":"([^"]+)"\}`)

// files adds the addresses written in the files under dir, and the machines in the
// files of a Collector.
func (n *nameList) files(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, a := range addressIn.FindAll(data, -1) {
			n.address(string(a), "an address in "+filepath.Base(p))
		}
		for _, m := range machineIn.FindAllSubmatch(data, -1) {
			if from := "the host." + string(m[1]) + " in " + filepath.Base(p); string(m[1]) == "name" {
				n.machineName(string(m[2]), from)
			} else {
				n.secretID(string(m[2]), from)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// personal are the keys that name a person or a machine, whatever is in them:
// also a hash or a short number that could be guessed.
var personal = regexp.MustCompile(`^(email|display-name|device-[a-z]+|oauth|sig):|/(person|user|device|machine)/`)

// ids adds what a report without the flag makes from a name: the keys of
// people and machines, and the ids that are hashes of one.
func (n *nameList) ids(r *schema.Report) {
	named := map[string]bool{}
	for _, o := range r.Observations {
		for _, k := range o.Keys {
			if personal.MatchString(k) {
				n.add(name{value: k, from: "a key of a person or machine"})
			}
		}
		if id, _ := o.Evidence["agent_id"].(string); personal.MatchString(id) {
			n.add(name{value: id, from: "a record's id of an agent of a person or on a machine"})
		}
		if raw, err := o.Canonical(); err == nil && n.in(string(raw)) {
			id := o.ContentSHA256()
			named[id] = true
			n.add(name{value: id, from: "the id of an observation that holds a name"})
		}
	}
	for _, a := range r.Agents {
		for _, k := range a.Keys {
			if !personal.MatchString(k) {
				continue
			}
			n.add(name{value: k, from: "a key of a person or machine"})
			n.add(name{value: schema.AgentID(k), from: "the id of an agent on a machine or of a person"})
			if _, device, ok := strings.Cut(k, "@dev_"); ok {
				n.add(name{value: "dev_" + device, from: "the id of a machine"})
			}
		}
	}
}

// in reports whether text holds one of the names.
func (n *nameList) in(text string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, v := range n.list {
		if v.in(text) {
			return true
		}
	}
	return false
}

var wordForms sync.Map // a name to the three patterns that find it as a word

// hash is what a hash looks like, or a part of one. A short id can be in it by chance.
var hash = regexp.MustCompile(`[0-9a-f]{12,}`)

func (v name) in(text string) bool {
	low := strings.ToLower(text)
	if !strings.Contains(low, v.value) {
		return false
	}
	if !v.word {
		return len(v.value) >= 12 || strings.Contains(hash.ReplaceAllString(low, "#"), v.value)
	}
	forms, ok := wordForms.Load(v.value)
	if !ok {
		q := regexp.QuoteMeta(v.value)
		first, rest := q[:1], q[1:]
		title := strings.ToUpper(first) + rest
		// Dana's, DANA, dana-notes, danas; danaHelper; askDana; and glued to
		// a word people call their agents by.
		forms, _ = wordForms.LoadOrStore(v.value, []*regexp.Regexp{
			regexp.MustCompile(`(?i)(?:^|[^\p{L}])` + q + `(?:['’]?s)?(?:[^\p{L}]|$)`),
			regexp.MustCompile(`(?:^|[^A-Za-z])[` + strings.ToUpper(first) + first + `]` + rest + `[A-Z]`),
			regexp.MustCompile(`[a-z]` + title + `(?:[^a-z]|$)`),
			regexp.MustCompile(`(?i)(?:^|[^\p{L}])` + q + `(?:bot|agent|gpt|assistant|helper)`),
		})
	}
	return slices.ContainsFunc(forms.([]*regexp.Regexp), func(re *regexp.Regexp) bool { return re.MatchString(text) })
}

// leaks looks for every name in every output: in its bytes as they are, for a
// name too long to be there by chance, and in each string it holds.
func (n *nameList) leaks(t *testing.T, outs []output) []leak {
	t.Helper()
	n.mu.Lock()
	names := slices.SortedFunc(maps.Values(n.list), func(a, b name) int { return cmp.Compare(a.value, b.value) })
	n.mu.Unlock()
	var found []leak
	for _, o := range outs {
		texts := stringsOf(t, o)
		raw := strings.ToLower(string(o.data))
		for _, v := range names {
			if i := slices.IndexFunc(texts, v.in); i >= 0 {
				found = append(found, leak{v, o.name, clipped(texts[i], v.value)})
			} else if !v.word && !strings.HasSuffix(o.name, ".html") && v.in(raw) {
				found = append(found, leak{v, o.name, clipped(raw, v.value)})
			}
		}
	}
	return found
}

// clipped is the text around the name in it.
func clipped(text, value string) string {
	i := max(strings.Index(strings.ToLower(text), value), 0)
	return fmt.Sprintf("%q", text[max(i-60, 0):min(i+len(value)+60, len(text))])
}

// stringsOf is every string an output holds: the keys and values of JSON, and
// the lines of anything else. The page's own words are not the run's: they are
// the same in the page of a report that holds nothing.
func stringsOf(t *testing.T, o output) []string {
	t.Helper()
	data := o.data
	if strings.HasSuffix(o.name, ".html") {
		block := htmlData.FindSubmatchIndex(data)
		if block == nil {
			t.Fatalf("%s has no data block", o.name)
		}
		empty, err := report.HTML(&schema.Report{}, report.Page{})
		if err != nil {
			t.Fatal(err)
		}
		own := htmlData.FindSubmatchIndex(empty)
		if !bytes.Equal(data[:block[2]], empty[:own[2]]) || !bytes.Equal(data[block[3]:], empty[own[3]:]) {
			t.Errorf("%s holds something of the run outside its data block", o.name)
		}
		data = data[block[2]:block[3]]
	}
	var v any
	if json.Unmarshal(data, &v) != nil {
		return strings.Split(string(data), "\n")
	}
	var out []string
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			for k, e := range v {
				out = append(out, k)
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

// shape is what a stand-in may not change about an agent.
func shape(a schema.Agent) string {
	score := -1
	if a.Score != nil {
		score = *a.Score
	}
	owner := "none"
	if a.Owner != nil {
		owner = fmt.Sprintf("%s %s %t", a.Owner.Via, a.Owner.Strength, a.Owner.Person != "")
	}
	return fmt.Sprintf("%s layer %d score %d %s partial %t %v not checked %v stage %s owner %s unowned %t keys %d fingerprints %d devices %d "+
		"touches %d risks %v parts %d confidence %d sources %v observations %d action %s",
		a.AgentType, a.Layer, score, a.Band, a.ScorePartial, a.Factors, a.NotChecked, a.Stage, owner, a.Unowned, len(a.Keys), len(a.Fingerprints),
		len(a.Devices), len(a.Touches), a.Risks, len(a.Parts), a.Confidence, a.Sources, len(a.Observations), a.Action)
}

// sameFindings: the flag changes names and nothing else.
func sameFindings(t *testing.T, plain, r *schema.Report) {
	t.Helper()
	if len(plain.Observations) != len(r.Observations) || len(plain.Agents) != len(r.Agents) || len(plain.Setups) != len(r.Setups) {
		t.Errorf("%d observations, %d agents and %d setups, want %d, %d and %d", len(r.Observations), len(r.Agents), len(r.Setups),
			len(plain.Observations), len(plain.Agents), len(plain.Setups))
	}
	shapes := func(r *schema.Report) []string {
		var out []string
		for _, a := range r.Agents {
			out = append(out, shape(a))
		}
		slices.Sort(out)
		return out
	}
	want, got := shapes(plain), shapes(r)
	for i := range min(len(want), len(got)) {
		if want[i] != got[i] {
			t.Errorf("an agent changed\n got %s\nwant %s", got[i], want[i])
			break
		}
	}
	if a, b := fmt.Sprintf("%+v", plain.Sources), fmt.Sprintf("%+v", r.Sources); a != b {
		t.Errorf("the sources changed\n got %s\nwant %s", b, a)
	}
	if a, b := fmt.Sprintf("%+v", plain.Recommendations), fmt.Sprintf("%+v", r.Recommendations); a != b {
		t.Errorf("the recommendations changed\n got %s\nwant %s", b, a)
	}
	// Every agent names its observations, and nothing else is unlisted.
	ids := map[string]bool{}
	for _, o := range r.Observations {
		ids[o.ContentSHA256()] = true
	}
	for _, a := range r.Agents {
		for _, id := range a.Observations {
			if !ids[id] {
				t.Errorf("agent %s names an observation the report does not hold", a.ID)
			}
		}
	}
	if a, b := len(report.Unlisted(plain)), len(report.Unlisted(r)); a != b {
		t.Errorf("%d unlisted observations, want %d", b, a)
	}
	// What holds no name is as it was.
	kept := 0
	now := map[string]bool{}
	for _, a := range r.Agents {
		now[a.ID+" "+a.Name] = true
	}
	for _, a := range plain.Agents {
		if now[a.ID+" "+a.Name] {
			kept++
		}
	}
	if kept < 20 {
		t.Errorf("only %d agents kept their id and name", kept)
	}
}

// aStandIn is what stands for a name in a text.
var aStandIn = regexp.MustCompile(`(?:p|m|id)-[bcdfghjklmnpqrstvwxz]{12}`)

// sameWords: what an agent is called stays, but for the names in it.
func sameWords(t *testing.T, names *nameList, plain, r *schema.Report) {
	t.Helper()
	want, got := ownWords(plain, names.in), ownWords(r, aStandIn.MatchString)
	for i := range min(len(want), len(got)) {
		if want[i] != got[i] {
			t.Errorf("the agents are called something else\n got %q\nwant %q", got, want)
			return
		}
	}
}

// ownWords is what each agent is called, without the words that hold a name.
func ownWords(r *schema.Report, named func(string) bool) []string {
	var out []string
	for _, a := range r.Agents {
		out = append(out, strings.Join(slices.DeleteFunc(strings.Fields(a.Name), named), " "))
	}
	slices.Sort(out)
	return out
}

// sameStandIns: a person or machine has one stand-in wherever it is named, and
// no two share one.
func sameStandIns(t *testing.T, plain, r *schema.Report) {
	t.Helper()
	counts := func(r *schema.Report, of func(schema.Observation) []string, ofAgent func(schema.Agent) []string) []int {
		n := map[string]int{}
		for _, o := range r.Observations {
			for _, v := range of(o) {
				n[v]++
			}
		}
		for _, a := range r.Agents {
			for _, v := range ofAgent(a) {
				n[v]++
			}
		}
		delete(n, "")
		return slices.Sorted(maps.Values(n))
	}
	text := func(v any) string { s, _ := v.(string); return s }
	keyed := func(keys []string, forms ...string) []string {
		var out []string
		for _, k := range keys {
			if form, _ := schema.ParseKey(k); slices.Contains(forms, form) {
				out = append(out, k[strings.LastIndex(k, ":")+1:])
			}
		}
		return out
	}
	for _, c := range []struct {
		what    string
		of      func(schema.Observation) []string
		ofAgent func(schema.Agent) []string
	}{
		{"people", func(o schema.Observation) []string {
			return append(keyed(o.Keys, schema.KeyEmail, schema.KeyOAuth), o.Person, text(o.Attributes["address"]), text(o.Attributes["person"]), text(o.Attributes["owner"]))
		}, func(a schema.Agent) []string {
			out := keyed(a.Keys, schema.KeyOAuth)
			if a.Owner != nil {
				out = append(out, a.Owner.Person, a.Owner.Account)
			}
			return out
		}},
		{"machines", func(o schema.Observation) []string {
			return append(keyed(o.Keys, schema.KeyDeviceName, schema.KeyDeviceSerial, schema.KeyDeviceUUID), schema.MachineOf(o.Source), text(o.Attributes["device"]))
		}, func(a schema.Agent) []string { return a.Devices }},
	} {
		want, got := counts(plain, c.of, c.ofAgent), counts(r, c.of, c.ofAgent)
		if len(want) == 0 || !slices.Equal(want, got) {
			t.Errorf("%s: each is named %v times, want %v", c.what, got, want)
		}
	}
}

// saysPseudonymized: a reader of any output can tell.
func saysPseudonymized(t *testing.T, out outcome) {
	t.Helper()
	if out.report.Run == nil || !out.report.Run.Pseudonymized {
		t.Error("report.json does not say that it is pseudonymized")
	}
	var sarif struct {
		Runs []struct {
			Properties struct {
				Pseudonymized bool `json:"pseudonymized"`
			} `json:"properties"`
		} `json:"runs"`
	}
	decodeWritten(t, out.written, ".sarif", &sarif)
	if len(sarif.Runs) != 1 || !sarif.Runs[0].Properties.Pseudonymized {
		t.Error("report.sarif does not say that it is pseudonymized")
	}
	if !strings.Contains(out.stdout, "seudonym") {
		t.Errorf("the summary does not say that it is pseudonymized:\n%s", out.stdout)
	}
}

// noKey: the key the stand-ins are made with is in the keychain or the state
// folder and nowhere else.
func noKey(t *testing.T, o org, outs []output) {
	t.Helper()
	var keys []string
	for _, f := range filesIn(t, o.stateDir, "the state folder") {
		if strings.HasSuffix(f.name, ": pseudonym.key") {
			keys = append(keys, strings.TrimSpace(string(f.data)))
		}
	}
	if item, err := o.keyring.Get("pseudonym-key"); err == nil {
		keys = slices.AppendSeq(keys, maps.Values(item.Credential))
	}
	if !slices.ContainsFunc(keys, func(k string) bool { return len(k) == 64 }) {
		t.Fatal("the run kept its key neither in the keychain nor in the state folder")
	}
	for _, k := range keys {
		for _, out := range outs {
			if len(k) == 64 && bytes.Contains(bytes.ToLower(out.data), []byte(k)) {
				t.Errorf("%s holds the key", out.name)
			}
		}
	}
}

// accountOfThisTest is the home folder name of whoever runs the test: the run
// prints where it wrote the report, which can be in that folder.
func accountOfThisTest(t *testing.T) string {
	t.Helper()
	dir, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Base(dir)
}

// namedParts are parts of the coding agents other than Claude Code that are
// called after people.
var namedParts = []string{"priya-review", "ask-omar", "sams-release", "moreau-scout", "whitlock-docs", "lee-planner", "dana-moreau.instructions.md"}

// repoServer is an MCP server that namedRepo sets up for a coding agent, called after a
// person. Only the page has its name.
const repoServer = "whitlock-crm"

// namedMachine is the planted machine with people's names where people put
// them: a subagent, a skill, a hook's matcher, an extension, a file of
// instructions and a project folder.
func namedMachine(t *testing.T) *endpoint.Env {
	t.Helper()
	env := plantedMachine(t)
	writeFiles(t, env.Root, map[string]string{
		"Users/dana/.codex/agents/priya-review.toml":                                           "name = \"priya-review\"\ndescription = \"Reviews\"\n",
		"Users/dana/.cursor/agents/ask-omar.md":                                                "---\nname: ask-omar\n---\nAsk.\n",
		"Users/dana/.cursor/skills/sams-release/SKILL.md":                                      "---\nname: sams-release\n---\nRelease.\n",
		"Users/dana/.gemini/agents/moreau-scout.md":                                            "---\nname: moreau-scout\n---\nLook.\n",
		"Users/dana/.gemini/extensions/whitlock-docs/gemini-extension.json":                    `{"name":"whitlock-docs","version":"1.0.0"}`,
		"Users/dana/.copilot/agents/lee-planner.agent.md":                                      "---\nname: lee-planner\n---\nPlan.\n",
		"Users/dana/Library/Application Support/Code/User/prompts/dana-moreau.instructions.md": "Be brief.\n",
		"Users/dana/.claude/agents/triage.md":                                                  "---\nname: Dana's triage\ntools: Read, ask_priya\n---\nSort the reports.\n",
		"Users/dana/.claude/skills/review/SKILL.md":                                            "---\nname: review-for-lee\n---\nReview the change.\n",
		"Users/lee/.claude/skills/standup/SKILL.md":                                            "---\nname: leeStandup\n---\nWrite the standup.\n",
		"Users/dana/.claude/agents/sams-research.md":                                           "---\nname: sams-research\ntools: Read\n---\nLook things up.\n",
	})
	return env
}

// namedRepo is the fixture repo with an agent file and subagents called after
// people. Tobias committed an agent a few days before now.
func namedRepo(t *testing.T, now time.Time) string {
	t.Helper()
	dir := plantedRepo(t)
	source, err := os.ReadFile(filepath.Join(dir, "src", "agents", "triage.py"))
	if err != nil {
		t.Fatal(err)
	}
	owners, err := os.ReadFile(filepath.Join(dir, "CODEOWNERS"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"CODEOWNERS":               string(owners) + "/docs/ dana@corp.test olga.finch@corp.test @casimir-wojno @acme/platform\n",
		"src/agents/triage_lee.py": string(source),
		".claude/agents/priya.md":  "---\nname: priya\ntools: Read\n---\nReview.\n",
		".cursor/mcp.json":         `{"mcpServers":{"` + repoServer + `":{"command":"notes"}}}`,
	}
	for account := range repoPeople {
		files[".claude/agents/"+account+".md"] = "---\nname: " + account + "-notes\ntools: Read\n---\nTake notes.\n"
	}
	writeFiles(t, dir, files)
	git(t, dir, "add", "-A")
	commit(t, dir, "files named after people")
	git(t, dir, "-c", "user.name=Rasmus", "-c", "user.email=rasmus.vinter@corp.test", "commit", "-q", "--allow-empty", "-m", "a change of long ago")
	// CODEOWNERS gives this one to nobody, so who committed it is its owner.
	writeFiles(t, dir, map[string]string{"src/rota/tobias.py": string(source)})
	git(t, dir, "add", "-A")
	day := now.AddDate(0, 0, -10).Format(time.RFC3339)
	t.Setenv("GIT_AUTHOR_DATE", day)
	t.Setenv("GIT_COMMITTER_DATE", day)
	git(t, dir, "-c", "user.name=Tobias", "-c", "user.email="+committer, "commit", "-q", "-m", "an agent of somebody who hides their address")
	return dir
}

// namedAnalyzer is the fake Analyzer over namedRepo, with agents and subagents
// called after people.
func namedAnalyzer(t *testing.T) string {
	t.Helper()
	exe := plantedAnalyzer(t)
	file := os.Getenv("E2E_FAKE_ANALYZER_OUT")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for from, to := range map[string]string{
		`"triage_agent"`:             `"triage_for_lee"`,
		`"src/agents/triage.py"`:     `"src/agents/triage_lee.py"`,
		`"support_agent"`:            `"Dana's support agent"`,
		`"lookup_order"`:             `"ask_sam"`,
		`"helper"`:                   `"priya"`,
		`".claude/agents/helper.md"`: `".claude/agents/priya.md"`,
	} {
		if !strings.Contains(text, from) {
			t.Fatalf("the Analyzer's scan does not hold %s", from)
		}
		text = strings.ReplaceAll(text, from, to)
	}
	var scan map[string]any
	if err := json.Unmarshal([]byte(text), &scan); err != nil {
		t.Fatal(err)
	}
	add := func(field string, entry map[string]any) {
		list, _ := scan[field].([]any)
		scan[field] = append(list, entry)
	}
	for _, account := range slices.Sorted(maps.Keys(repoPeople)) {
		add("subagents", map[string]any{"name": account + "-notes", "tools": []any{"Read"}, "file_path": ".claude/agents/" + account + ".md", "start_line": 1, "end_line": 5})
	}
	add("agents", map[string]any{"sdk": "openai_agents", "class": "Agent", "language": "python", "name": "rota_agent", "file_path": "src/rota/tobias.py", "start_line": 3, "end_line": 3})
	if raw, err = json.Marshal(scan); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return exe
}
