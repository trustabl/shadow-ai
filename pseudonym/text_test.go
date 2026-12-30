package pseudonym

import (
	"strings"
	"testing"
)

const testKeyText = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func testKey(t testing.TB) Key {
	t.Helper()
	k, err := ParseKey(testKeyText)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// people is a Replacer that knows a company's people and machines.
func people(t testing.TB) *Replacer {
	t.Helper()
	r := New()
	r.UseKey(testKey(t))
	r.Keep("Claude Code", "cursor", "GitHub Copilot", "Monica")
	r.Learn([]string{
		"dana.smith@corp.test", "sam@corp.test", "lee@corp.test", "marina@corp.test", "ina@corp.test",
		"grant.hill@corp.test", "will.page@corp.test", "hr.owner@corp.test", "support@corp.test",
		"jörg.müller@corp.test", "joerg.mueller@corp.test", "cursor@corp.test", "maria.o'brien@corp.test",
		"svc-nightly-report@corp.test", "kmcdonald@corp.test", "monica@corp.test",
	}, []string{"danasmith", `CORP\omar`, "priya2", "root"},
		[]string{"Sams-MacBook-Pro.local", "sam-s-macbook-pro", "build-07", "dana-win11", "lp-0142.corp.test", "WIN-0077", "ACME-LT-0142", "desktop"})
	return r
}

// named writes the stand-ins in s as the names they stand for: <sam>.
func named(r *Replacer, s string, names ...string) string {
	for _, n := range names {
		s = strings.ReplaceAll(s, r.key.address(n), "<@"+n+">")
		s = strings.ReplaceAll(s, r.key.name(n), "<"+n+">")
		s = strings.ReplaceAll(s, r.key.machine(n), "<#"+n+">")
	}
	return s
}

func TestText(t *testing.T) {
	r := people(t)
	names := []string{
		"dana.smith@corp.test", "sam@corp.test", "zoe@elsewhere.test", "danasmith", "dana", "smith", "dsmith", "danas", "smithdana", "sam", "lee",
		"marina", "ina", "grant", "granthill", "ghill", "will", "willpage", "wpage", "hrowner", "omar", "priya", "priya2", "jorg", "muller", "jorgmuller", "mueller",
		"joergmueller", "obrien", "mariaobrien", "maria", "svcnightlyreport", "kmcdonald", "kevin", "root", "ubuntu", "someone",
		"sams-macbook-pro.local", "sams-macbook-pro", "sam-s-macbook-pro", "build-07", "dana-win11", "lp-0142.corp.test", "lp-0142", "win-0077", "acme-lt-0142",
	}
	for _, c := range []struct{ in, want string }{
		// Addresses, also those of people nobody told it of.
		{"ask dana.smith@corp.test", "ask <@dana.smith@corp.test>"},
		{"Ask Zoe@Elsewhere.test now", "Ask <@zoe@elsewhere.test> now"},
		{"mailto=sam%40corp.test", "mailto=<@sam@corp.test>"},
		{"git@github.com and tool@1.2.3 stay", "git@github.com and tool@1.2.3 stay"},
		// Every way to write a name.
		{"Dana Smith", "<danasmith>"},
		{"dana.smith", "<danasmith>"},
		{"DANA_SMITH", "<danasmith>"},
		{"danaSmith", "<danasmith>"},
		{"Smith, Dana", "<smithdana>"},
		{"D. Smith", "<dsmith>"},
		{"dsmith", "<dsmith>"},
		{"danas", "<dana>-s"},
		{"danasbot", "<dana>-sbot"},
		{"Dana's agent", "<dana>'s agent"},
		{"Dana’s agent", "<dana>’s agent"},
		{"Smith team", "<smith> team"},
		{"dana-research-agent", "<dana>-research-agent"},
		{"danaExpenses", "<dana>-Expenses"},
		{"ExpensesDana", "Expenses-<dana>"},
		{"for_dana_v2", "for_<dana>_v2"},
		{"dana2", "<dana>-2"},
		{"Priya2", "<priya2>"},
		{"priya", "<priya>"},
		{"omar's flow", "<omar>'s flow"},
		{"KMcDonald", "<kmcdonald>"},
		{"Maria O'Brien", "<mariaobrien>"},
		{"obrien", "<obrien>"},
		{"Jörg Müller", "<jorgmuller>"},
		{"Jorg", "<jorg>"},
		{"MÜLLER", "<muller>"},
		// Joined to another word.
		{"leebot", "<lee>-bot"},
		{"danaagent", "<dana>-agent"},
		{"askdana", "ask-<dana>"},
		{"mydanasmithagent", "my-<danasmith>-agent"},
		{"agentmarina", "agent-<marina>"},
		// Words that only look like a name.
		{"timeline and sample and fleet and sleep", "timeline and sample and fleet and sleep"},
		{"in a word", "in a word"},
		{"signInAsUser", "signInAsUser"},
		{"Ina", "<ina>"},
		{"mar-ina", "<marina>"},
		// Ordinary words that are a name too.
		{"Grant access to the page and it will page you", "Grant access to the page and it will page you"},
		{"Grant's notes", "<grant>'s notes"},
		{"Grant Hill", "<granthill>"},
		{"grant.hill", "<granthill>"},
		{"will page", "will page"},
		{"Will Page", "<willpage>"},
		{"the pass will page", "the pass will page"},
		{"willPage", "<willpage>"},
		{"Support desk and support@corp.test", "Support desk and " + r.key.address("support@corp.test")},
		{"Cursor and Claude Code", "Cursor and Claude Code"},
		// A shared account in ordinary words is found as it is written.
		{"hr.owner and HR owner", "<hrowner> and HR owner"},
		{"svc-nightly-report runs the nightly report", "<svcnightlyreport> runs the nightly report"},
		// Machines.
		{"Sams-MacBook-Pro.local", "<#sams-macbook-pro.local>"},
		{"Sam's MacBook Pro", "<#sam-s-macbook-pro>"},
		{"sams-macbook-pro", "<#sams-macbook-pro>"},
		{"on build-07, not build 07", "on <#build-07>, not build 07"},
		{"dana-win11", "<#dana-win11>"},
		{"lp-0142.corp.test and lp-0142", "<#lp-0142.corp.test> and <#lp-0142>"},
		{"win-0077", "<#win-0077>"},
		{"acme-lt-0142 is github.com/acme/app", "<#acme-lt-0142> is github.com/acme/app"},
		{"the desktop app", "the desktop app"},
		// Home folders.
		{"/Users/kevin/agents", "/Users/<kevin>/agents"},
		{"/home/kevin", "/home/<kevin>"},
		{`C:\Users\Kevin\x`, `C:\Users\<kevin>\x`},
		{`"C:\\Users\\Kevin\\x"`, `"C:\\Users\\<kevin>\\x"`},
		{`c:/users/Dana Smith/x`, `c:/users/<danasmith>/x`},
		{"read /Users/kevin failed, see /tmp/x", "read /Users/<kevin> failed, see /tmp/x"},
		{"file:///Users/kevin/x", "file:///Users/<kevin>/x"},
		{"/mnt/c/Users/kevin/x", "/mnt/c/Users/<kevin>/x"},
		{"/Users/Shared/x", "/Users/Shared/x"},
		{"app/users/agent.py", "app/users/agent.py"},
		{"https://h.test/users/42", "https://h.test/users/42"},
		// Ids.
		{"dsc_0123456789abcdef", "dsc_0123456789abcdef"},
		{"0Xx5g0000000SVCAGT", "0Xx5g0000000SVCAGT"},
		{"4f1d2c3b-5a6e-4d7c-9b8a-1e2f3a4b5c6d", "4f1d2c3b-5a6e-4d7c-9b8a-1e2f3a4b5c6d"},
		{"sha256:4a2225c775a2e8735f73d9e61fa1aade5a26554e8ea6dd088bf3c2b7b86d05db", "sha256:4a2225c775a2e8735f73d9e61fa1aade5a26554e8ea6dd088bf3c2b7b86d05db"},
		{"", ""}, {"a", "a"}, {"é", "é"},
	} {
		got := r.Text(c.in)
		if s := named(r, got, names...); s != named(r, c.want, names...) {
			t.Errorf("Text(%q)\n got %s\nwant %s", c.in, s, c.want)
		}
		if again := r.Text(got); again != got {
			t.Errorf("Text(%q) changes %q again to %q", c.in, got, again)
		}
	}
}
