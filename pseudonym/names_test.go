package pseudonym

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

// directory is a Replacer that heard of one person in a company's directory. An
// address of their number says nothing of their name.
func directory(t testing.TB, names ...string) *Replacer {
	t.Helper()
	r := New()
	r.UseKey(testKey(t))
	for i, n := range names {
		r.Hear([]byte(mustJSON(t, map[string]string{"displayName": n, "userPrincipalName": fmt.Sprintf("e%d@corp.test", 1000+i)})))
	}
	return r
}

// People's names as their directory writes them, and the ways to write them in
// the name of an agent.
func TestText_PeopleOfADirectory(t *testing.T) {
	for _, c := range []struct {
		name string
		// parts are what no text may still hold.
		parts, texts []string
	}{
		{"April Lim", []string{"april", "lim"}, []string{"April Lim support", "april.lim", "april-lim-bot", "aprillim", "AprilLim", "alim", "Lim's bot",
			"April's helper", "ask_aprillim", "limapril", "APRIL LIM"}},
		// Nothing but ordinary words.
		{"April Banks", []string{"april", "banks"}, []string{"April Banks", "april-banks", "aprilBanks", "abanks", "banksa", "Banks' notes", "April's flow", "Banks, April"}},
		{"Will Page", []string{"will", "page"}, []string{"Will Page", "will.page", "wpage", "Will's bot", "Page's bot"}},
		{"Apple Bean", []string{"apple", "bean"}, []string{"Apple Bean agent", "apple.bean", "abean"}},
		{"Monica Harvey", []string{"monica", "harvey"}, []string{"mharvey", "monica-harvey", "Monica's bot"}},
		// Particles, double names and several family names.
		{"Anne-Marie van der Berg", []string{"anne", "marie", "berg"}, []string{"vanderberg helper", "amvanderberg-expenses", "annemarie weekly", "avanderberg",
			"amvdberg", "avdberg", "vdberg's flow", "van der Berg's flow", "annemarie.vanderberg", "aberg", "bergannemarie", "derberg", "anne_marie", "vanderberga"}},
		{"Juan de la Cruz", []string{"juan", "cruz"}, []string{"delacruz", "jdelacruz", "lacruz", "juandelacruz", "juanc", "cruzj", "de-la-cruz", "dlcruz"}},
		{"Khalid bin Salman", []string{"khalid", "salman"}, []string{"binsalman", "kbinsalman", "khalidbinsalman", "ksalman"}},
		{"María García López", []string{"maria", "garcia", "lopez"}, []string{"mgarcia", "mglopez", "garcialopez", "mariagarcia", "Maria Garcia's bot", "mgarcialopez"}},
		{"Seán O'Connor-Walsh", []string{"sean", "connor", "walsh"}, []string{"oconnorwalsh", "soconnor", "seanoconnor", "O’Connor's bot"}},
		// The family name first.
		{"Smith, Dana", []string{"dana", "smith"}, []string{"Dana Smith", "dsmith", "danasmith", "smithdana", "smithd"}},
		{"Tanaka Yuki", []string{"tanaka", "yuki"}, []string{"ytanaka", "yukit", "yuki.tanaka", "tanakay"}},
		// Letters that are written in two ways.
		{"Jörg Müller", []string{"jorg", "joerg", "jörg", "muller", "mueller", "müller"}, []string{"Mueller's bot", "joerg.mueller", "jmueller", "jmuller",
			"JÖRG MÜLLER", "Joerg", "muellerj", "jo\u0308rg mu\u0308ller"}},
		{"Åsa Sandström", []string{"asa", "aasa", "åsa", "sandstr"}, []string{"aasa.sandstroem", "asandstroem", "asandstrom", "Aasa's bot", "Åsa"}},
		{"Søren Nørgaard", []string{"soren", "soeren", "søren", "norgaard", "noergaard"}, []string{"soeren", "snoergaard", "snorgaard", "Søren's bot"}},
		// Scripts that write no space between words.
		{"王小明", []string{"王", "小明"}, []string{"王小明的助手", "给王小明写邮件的助手", "小明的助手", "AI王小明bot", "王小明", "给小明发邮件的助手", "小明周报助手"}},
		{"王建设", []string{"建设"}, []string{"王建设", "建设的助手", "给建设老师发邮件"}}, // the word for construction
		{"王伟", []string{"王伟"}, []string{"王伟的发票助手", "helper王伟", "助手王伟和王伟"}},
		{"田中太郎", []string{"田中", "太郎"}, []string{"田中太郎さんのエージェント", "田中さんの経費", "太郎bot", "毎朝太郎に通知", "経費を田中に送る"}},
		{"김민준", []string{"김민", "민준"}, []string{"김민준의 비서", "민준이의 비서", "민준전용비서"}},
		{"남궁민수", []string{"남궁", "민수"}, []string{"남궁민수 비서", "남궁님 일정", "주간민수보고"}},
		{"高橋みなみ", []string{"高橋", "みなみ"}, []string{"高橋みなみのボット", "高橋さん", "みなみ", "高橋ボット"}},
		{"Wei Zhang (张伟)", []string{"zhang", "张伟"}, []string{"张伟的助手", "Zhang's helper", "wzhang"}},
		// What a company adds to a name.
		{"Dana Moreau - Acme Research", []string{"dana", "moreau"}, []string{"dana.moreau", "dmoreau", "Moreau's bot"}},
		{"Will Page | Sales", []string{"will", "page"}, []string{"Will Page", "wpage", "will.page"}},
		{"Dr. Omar Said, PhD", []string{"omar", "said"}, []string{"omar.said", "Omar Said", "osaid"}},
		{"Dr. Grace Baker PhD", []string{"grace", "baker"}, []string{"Grace Baker desk", "gbaker", "Baker's bot"}},
		{"Prof. Dipl. Ing. Baker, Grace M.D.", []string{"grace", "baker"}, []string{"Grace Baker desk", "grace.baker"}},
		// A word of a team or a product is a family name as well.
		{"Grace Sales", []string{"grace", "sales"}, []string{"Grace Sales desk", "grace.sales", "gsales"}},
		{"Cody Banks", []string{"cody", "banks"}, []string{"Cody Banks desk", "cody.banks", "Cody's bot"}},
		{"Иван Петров", []string{"иван", "петров"}, []string{"Иван Петров", "иван-помощник", "помощник_петров"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := directory(t, c.name)
			for _, s := range c.texts {
				got := r.Text(s)
				for _, part := range c.parts {
					if strings.Contains(strings.ToLower(got), part) {
						t.Errorf("Text(%q) = %q", s, got)
						break
					}
				}
				if again := r.Text(got); again != got {
					t.Errorf("Text(%q) changes %q again to %q", s, got, again)
				}
			}
		})
	}
}

// Ordinary words stay where nothing shows that a person is meant, and so do the
// names of teams and products, and words that a name is only a part of.
func TestText_OrdinaryWordsStay(t *testing.T) {
	r := directory(t, "April Lim", "Will Page", "April Banks", "West Sales", "Release Notes", "Support Desk", "Blue Room", "An To", "Anne van der Berg",
		"Sue Poe", "Joel Noe", "王建设", "陈文化", "周一鸣", "マリア", "マイケル", "高橋マイ", "이상준", "김지원", "GitHub Actions", "Claude Code")
	r.Keep("GitHub", "Claude Code")
	r.Learn(nil, []string{"claude-code"}, []string{"gpu-oauth2proxy", "runner-ec2metadata", "ci-ubuntu2204lts", "mail-server", "nyc-web01prod02"})
	r.Hear([]byte(`{"picture":"https://cdn.corp.test/vantiq-logo@2x.png","devices":[{"hostname":"nas","serial":"Unspecified"}]}`))
	for _, s := range []string{
		"The April numbers", "an agent that will page you to the bank", "how to page the van der desk", "Release notes agent", "Support desk helper",
		"West sales forecast", "Notes for an email", "the van and the bank", "a blue room", "Agent to answer",
		"su wrapper", "Run su - root", "PO approvals", "jo agent", "no agent", "基础建设报告", "企业文化助手", "周一例会助手", "クリア処理", "マイページの案内", "이상탐지 비서", "업무지원 봇", "GitHub Actions reviewer",
		"Claude Code", "claude-code", "oauth2proxy", "ec2metadata", "image ubuntu2204lts", "Mail Server agent", "web01prod02 image", "Vantiq triage",
		"logo@2x.png", "Unspecified error",
	} {
		if got := r.Text(s); got != s {
			t.Errorf("Text(%q) = %q", s, got)
		}
	}
}

// A word of any size takes a time that grows with it. The first two would keep a
// run busy for hours if they were cut at every name.
func TestText_LongWord(t *testing.T) {
	r := directory(t, "王小明", "Dana Moreau")
	for _, s := range []string{strings.Repeat("王小明", 50000), strings.Repeat("danamoreau", 20000), strings.Repeat("山さん", 50000)} {
		got := r.Text(s)
		if strings.Contains(got, "小明") || strings.Contains(got, "moreau") {
			t.Errorf("a name stays in a word of %d bytes", len(s))
		}
		if strings.Contains(s, "山") && got != s {
			t.Error("a word with no name in it changes")
		}
	}
	if got := r.Text("ask " + strings.Repeat("x", 990) + "danamoreau now"); strings.Contains(got, "moreau") || !strings.HasPrefix(got, "ask ") || !strings.HasSuffix(got, " now") {
		t.Errorf("the words around a long one change: %.60q", got)
	}
}

// On what belongs to somebody whose name is an ordinary word, the word is their
// name, but not in the middle of a sentence. A stand-in there would tell which
// word it stands for.
func TestReport_OrdinaryWordOfTheOwner(t *testing.T) {
	r := New()
	r.UseKey(testKey(t))
	r.Hear([]byte(`{"mail":"will@corp.test","displayName":"Will Page"}`))
	will := r.Text("Will's")
	will = strings.TrimSuffix(will, "'s")
	for _, c := range []struct{ name, want string }{
		{"Will helper", will + " helper"},
		{"will-helper", will + "-helper"},
		{"will helper", will + " helper"},
		{"notes for will only", "notes for " + will + " only"},
		{"the agent that will page you", "the agent that will page you"},
	} {
		in := &schema.Report{Observations: []schema.Observation{{Kind: schema.KindAgent, Name: c.name, Person: "will@corp.test",
			Evidence: map[string]any{"kind": "platform_record"}}}}
		if got := r.Report(in).Observations[0].Name; got != c.want {
			t.Errorf("%q turns into %q, want %q", c.name, got, c.want)
		}
	}
}

// How services write the address of somebody from outside.
func TestText_OtherAddresses(t *testing.T) {
	r := New()
	r.UseKey(testKey(t))
	r.Learn([]string{"tobias_wren.example#EXT#@corp.test", "48213+zoe-quill@users.noreply.github.com", "1234-okafor@users.noreply.gitlab.com"}, nil, nil)
	tobias := r.key.address("tobias@wren.example")
	for in, want := range map[string]string{
		"ask tobias_wren.example#EXT#@corp.test":        "ask " + tobias,
		"ask tobias_wren.example#ext#%40corp.test now":  "ask " + tobias + " now",
		"ask tobias@wren.example":                       "ask " + tobias,
		"tobias-notes":                                  r.key.name("tobias") + "-notes",
		"zoe-quill-bot":                                 r.key.name("zoequill") + "-bot",
		"zoequill":                                      r.key.name("zoequill"),
		"okafor's bot":                                  r.key.name("okafor") + "'s bot",
		"48213+zoe-quill@users.noreply.github.com":      r.key.address("48213+zoe-quill@users.noreply.github.com"),
		"https://acme-my.sharepoint.com/personal/x_y/a": "https://acme-my.sharepoint.com/personal/" + r.key.name("x_y") + "/a",
	} {
		if got := r.Text(in); got != want {
			t.Errorf("Text(%q)\n got %s\nwant %s", in, got, want)
		}
	}
	// A country's domain is no company's name.
	r = New()
	r.UseKey(testKey(t))
	r.Learn([]string{"m.ng@acme.com.ng", "ada@acme.com.ng"}, nil, nil)
	r.Hear([]byte(`{"mail":"m.ng@acme.com.ng","displayName":"Mei Ng"}`))
	if got := r.Text("Ng's bot at Acme"); strings.Contains(got, "Ng") || !strings.HasSuffix(got, " at Acme") {
		t.Errorf("Ng's bot turns into %q", got)
	}
}

// A serial number stands in the names that machines get when they are set up, and
// in the names that people give to what runs on them.
func TestText_Serials(t *testing.T) {
	r := New()
	r.UseKey(testKey(t))
	r.Hear([]byte(`{"hosts":[{"hostname":"mac-0142","hardware_serial":"C02ABC123DEF"},{"hostname":"desktop-4f7k2l1","hardware_serial":"5CD1234XYZ"},` +
		`{"hostname":"vm-1","hardware_serial":"None"},{"hostname":"vm-2","hardware_serial":"0"}]}`))
	r.Learn(nil, nil, []string{"nyc-pf3kx0ab", "desktop-ab12cdef"})
	// The scan of a machine gives only the hash of its serial number and hardware id.
	uuid := "4f1d2c3b-5a6e-4d7c-9b8a-1e2f3a4b5c6d"
	r.LearnFrom([]schema.Observation{{Keys: []string{sha256Key("device-serial", "HXQPLMWRTY"), sha256Key("device-serial", "7XK9Q"), sha256Key("device-uuid", uuid)}}})
	for in, want := range map[string]string{
		"agent-C02ABC123DEF":          "agent-" + r.key.id("C02ABC123DEF"),
		"agent on c02abc123def":       "agent on " + r.key.id("C02ABC123DEF"),
		"kiosk_5cd1234xyz_helper":     "kiosk_" + r.key.id("5CD1234XYZ") + "_helper",
		"runs on 4F7K2L1":             "runs on " + r.key.id("4F7K2L1"),
		"None of the 0 agents 100":    "None of the 0 agents 100",
		"agent-HXQPLMWRTY":            "agent-" + r.key.id("HXQPLMWRTY"),
		"kiosk 7xk9q":                 "kiosk " + r.key.id("7XK9Q"),
		"on " + strings.ToUpper(uuid): "on " + r.key.id(uuid),
		"PF3KX0AB notes":              r.key.id("PF3KX0AB") + " notes",
		"runs on AB12CDEF":            "runs on " + r.key.id("AB12CDEF"),
	} {
		if got := r.Text(in); got != want {
			t.Errorf("Text(%q)\n got %s\nwant %s", in, got, want)
		}
	}
}

func sha256Key(prefix, v string) string {
	return fmt.Sprintf("%s:%x", prefix, sha256.Sum256([]byte(v)))
}

// Files and programs whose names look like somebody's machine.
func TestReport_FilesAreNoMachines(t *testing.T) {
	names := []string{"tsconfig.local.json", "settings.local.json reader", ".env.local", "config/.env.local", "redis-desktop", "kubernetes-desktop", "jenkins-desktop"}
	in := &schema.Report{}
	for _, n := range append(names, "kevins-desktop notes", "nas-0142.local") {
		in.Observations = append(in.Observations, schema.Observation{Kind: schema.KindAgent, Name: n, Evidence: map[string]any{"kind": "repo_file"}})
	}
	r := New()
	r.UseKey(testKey(t))
	r.Keep("Redis", "Jenkins")
	out := r.Report(in)
	for i, n := range names {
		if got := out.Observations[i].Name; got != n {
			t.Errorf("%s turns into %s", n, got)
		}
	}
	for i, n := range []string{"kevin", "nas-0142"} {
		if got := out.Observations[len(names)+i].Name; strings.Contains(got, n) {
			t.Errorf("%s stays in %q", n, got)
		}
	}
}

// Names that are no text a person would type: the run still ends.
func TestLearn_OddNames(t *testing.T) {
	r := New()
	r.UseKey(testKey(t))
	odd := []string{".", "..", "-", "_", " ", "'", "'s", "#", "@", "a@", "@b", ".local", "..local", "-.local", "\xff", "\xff\xfe.corp.test", "/", `\`, "ü", "\u0308", "王", "ー",
		"0", "00", ", ", "a, b, c", " - ", "()", "(((", "[a](b)", "#ext#@corp.test", "_#ext#@corp.test", "a_#ext#@corp.test"}
	r.Learn(odd, odd, odd)
	for _, s := range odd {
		r.LearnHome(s)
		r.LearnHome("/home/" + s)
		r.LearnHome(`C:\Users\` + s)
		r.Hear([]byte(mustJSON(t, map[string]string{"displayName": s, "mail": s, "login": s, "givenName": s, "surname": s, "hardware_serial": s, "hostname": s})))
	}
	for _, s := range odd {
		r.Text(s)
		r.Text("the agent of " + s + "'s " + s)
	}
	if got := r.Text("/home/dana\xff/x and /home/sam/x"); strings.Contains(got, "sam") {
		t.Errorf("%q", got)
	}
}

func FuzzReplacer(f *testing.F) {
	f.Add("April Lim", "April Lim's bot on dana-mbp.local in /Users/april/x")
	f.Add("Anne-Marie van der Berg", "amvanderberg")
	f.Add("王小明", "给王小明写邮件的助手")
	f.Add("Jörg Müller", "joerg.mueller@corp.test")
	f.Fuzz(func(t *testing.T, name, text string) {
		if len(name) > 200 || len(text) > 2000 {
			return
		}
		r := New()
		r.UseKey(testKey(t))
		r.Learn([]string{name + "@corp.test"}, []string{name}, []string{name})
		r.LearnHome("/home/" + name)
		r.Hear([]byte(mustJSON(t, map[string]string{"displayName": name, "mail": "e1@corp.test", "hardware_serial": name})))
		once := r.Text(text)
		if again := r.Text(once); again != once {
			t.Errorf("knowing %q, %q turns into %q and then into %q", name, text, once, again)
		}
		r.Report(&schema.Report{Machine: name, Observations: []schema.Observation{{Name: text, Person: name}}})
	})
}
