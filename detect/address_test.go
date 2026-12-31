package detect_test

import (
	"context"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/signatures"
)

// recorder answers every request by itself, so none leaves this machine, and keeps
// which token was going to which host. It refuses the token "ended-token".
type recorder struct {
	mu   sync.Mutex
	sent []string
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	token := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	r.sent = append(r.sent, token+" to "+strings.ToLower(req.URL.Host))
	status := http.StatusOK
	if token == "ended-token" {
		status = http.StatusUnauthorized
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{}`)), Request: req}, nil
}

// took gives what was sent since the last call, each once.
func (r *recorder) took() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	slices.Sort(r.sent)
	out := strings.Join(slices.Compact(r.sent), ", ")
	r.sent = nil
	return out
}

// codeHost is a source whose address may be left out, and then means the public
// server. A token is named after the server it is for.
type codeHost struct {
	id   string
	conn connector.Connector
	// public and corp are the addresses of the public server and of a company's own.
	public, corp string
	// toPublic and toCorp are how the recorder names a token sent where it belongs.
	toPublic, toCorp string
	// corpHost is the variable of the vendor's own tool that names the company's server.
	corpHost map[string]string
	// login is a login of the public server, corpLogin one of the company's, and job a
	// CI job on the company's server that has a token.
	login, corpLogin, job, publicJob map[string]string
	// tokenVar and jobVar are the variables of the token and of the server in a job.
	tokenVar, jobVar string
	// program is the command line that prints the login the vendor's own tool keeps for
	// the public server.
	program string
	// others are variables of other tools, each with a value that names the company's
	// server, and same are values of them that name the public one, or none.
	others, same [][2]string
	// publicHost names the public server where the vendor's own tool reads it, and
	// apiHost is where that one is asked.
	publicHost map[string]string
	apiHost    string
}

func codeHosts() []codeHost {
	none := func(context.Context, repos.Target) (*repos.Found, error) { return &repos.Found{}, nil }
	return []codeHost{
		{
			id: "gitlab", conn: repos.GitLab(none), public: "https://gitlab.com", corp: "https://gitlab.corp.test",
			toPublic: "public-token to gitlab.com", toCorp: "corp-token to gitlab.corp.test",
			corpHost:  map[string]string{"GITLAB_HOST": "gitlab.corp.test"},
			login:     map[string]string{"GITLAB_TOKEN": "public-token"},
			corpLogin: map[string]string{"GITLAB_TOKEN": "corp-token", "GITLAB_HOST": "gitlab.corp.test"},
			job:       map[string]string{"GITLAB_TOKEN": "corp-token", "GITLAB_CI": "true", "CI_SERVER_URL": "https://gitlab.corp.test"},
			publicJob: map[string]string{"GITLAB_TOKEN": "public-token", "GITLAB_CI": "true", "CI_SERVER_URL": "https://gitlab.com"},
			tokenVar:  "GITLAB_TOKEN", jobVar: "CI_SERVER_URL", program: "glab config get token --host gitlab.com",
			others: [][2]string{
				{"GITLAB_BASE_URL", "https://gitlab.corp.test/api/v4/"}, {"GITLAB_URL", "http://gitlab.corp.test"},
				{"GL_URL", "https://gitlab.corp.test"}, {"GITLAB_API_HOST", "gitlab.corp.test"},
				{"GITLAB_REPO", "https://gitlab.corp.test/acme/bot"}, {"GITLAB_REPO", "git@gitlab.corp.test:acme/bot.git"},
				{"GITLAB_REPO", "gitlab.corp.test/acme/team/bot"}, {"GITLAB_REPO", "gitlab.corp.test:8443/acme/bot"},
			},
			same: [][2]string{
				{"GITLAB_BASE_URL", "https://gitlab.com/api/v4/"}, {"GITLAB_URL", " https://GitLab.com "}, {"GITLAB_URL", "git@gitlab.com:acme/bot.git"},
				{"GL_URL", ""}, {"GITLAB_API_HOST", "gitlab.com"}, {"GITLAB_REPO", "acme/bot"}, {"GITLAB_REPO", "acme/team/bot"},
				{"GITLAB_REPO", "acme.io/bot"}, {"GITLAB_REPO", "GitLab.com/acme/bot"}, {"GITLAB_REPO", "git@gitlab.com:acme/bot.git"},
				{"GITLAB_REPO", "https://gitlab.com/acme/bot"}, {"GITLAB_REPO", "ssh://git@GitLab.com:22/acme/bot"},
			},
			publicHost: map[string]string{"GITLAB_HOST": "gitlab.com"}, apiHost: "gitlab.com",
		},
		{
			id: "github", conn: repos.GitHub(none), public: "https://github.com", corp: "https://ghe.corp.test",
			toPublic: "public-token to api.github.com", toCorp: "corp-token to ghe.corp.test",
			corpHost:  map[string]string{"GH_HOST": "ghe.corp.test"},
			login:     map[string]string{"GITHUB_TOKEN": "public-token"},
			corpLogin: map[string]string{"GH_ENTERPRISE_TOKEN": "corp-token", "GH_HOST": "ghe.corp.test"},
			job:       map[string]string{"GITHUB_TOKEN": "corp-token", "GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://ghe.corp.test"},
			publicJob: map[string]string{"GITHUB_TOKEN": "public-token", "GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://github.com", "GITHUB_API_URL": "https://api.github.com"},
			tokenVar:  "GITHUB_TOKEN", jobVar: "GITHUB_SERVER_URL", program: "gh auth token --hostname github.com",
			others: [][2]string{
				{"GITHUB_BASE_URL", "https://ghe.corp.test/api/v3/"}, {"GITHUB_API_URL", "https://ghe.corp.test/api/v3"},
				{"GITHUB_URL", "https://ghe.corp.test"}, {"GITHUB_URL", "git@ghe.corp.test:acme/bot.git"}, {"GH_URL", "https://ghe.corp.test"},
				{"GITHUB_HOST", "ghe.corp.test"}, {"GH_REPO", "ghe.corp.test/acme/bot"}, {"GH_REPO", "https://ghe.corp.test/acme/bot"},
			},
			same: [][2]string{
				{"GITHUB_BASE_URL", "https://api.github.com/"}, {"GITHUB_API_URL", "https://api.github.com"}, {"GITHUB_URL", "https://github.com"},
				{"GITHUB_URL", "git@github.com:acme/bot.git"}, {"GITHUB_URL", "https://www.github.com/acme/bot"}, {"GH_URL", " "},
				{"GITHUB_HOST", "GitHub.com"}, {"GH_REPO", "acme/bot"}, {"GH_REPO", "GitHub.com/acme/bot"}, {"GH_REPO", "https://github.com/acme/bot"},
			},
			publicHost: map[string]string{"GH_HOST": "github.com"}, apiHost: "api.github.com",
		},
	}
}

// survey looks for the source and then runs it, and gives what was sent in each part.
// prints is what a command line prints, for a program that is on this machine.
func (h codeHost) survey(t *testing.T, stored *detect.Item, prints map[string]string, vars ...map[string]string) (s detect.Source, looking, running string) {
	t.Helper()
	return h.surveyWith(t, nil, stored, prints, vars...)
}

// surveyWith is survey with another keychain than the empty one.
func (h codeHost) surveyWith(t *testing.T, kr detect.Keyring, stored *detect.Item, prints map[string]string, vars ...map[string]string) (s detect.Source, looking, running string) {
	t.Helper()
	all := map[string]string{detect.VarName(h.id, "orgs"): "acme"}
	for _, v := range vars {
		maps.Copy(all, v)
	}
	reg, err := connector.NewRegistry(h.conn)
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	client := connector.ClientOptions{Transport: rec}
	m := detecttest.Machine{GOOS: "linux", Vars: all, Path: map[string]string{}, Output: map[string][]byte{}}
	for line, out := range prints {
		name, _, _ := strings.Cut(line, " ")
		m.Path[name], m.Output[line] = "/usr/bin/"+name, []byte(out)
	}
	o := opts(t, reg, m)
	o.Client = connector.NewClient(client)
	o.Only = []string{h.id}
	if kr != nil {
		o.Keyring = kr
	}
	if stored != nil {
		if err := o.Keyring.Set(h.id, *stored); err != nil {
			t.Fatal(err)
		}
	}
	p, err := detect.Survey(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	looking = rec.took()
	bundle, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	results, err := (&connector.Runner{Client: client, Signatures: bundle}).Run(t.Context(), p.Jobs())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		// A panic ends the pass early, and the runner hides it.
		if r.Problem != nil && strings.Contains(r.Problem.Message, "failed while reading") {
			t.Fatalf("the pass over %s panicked", r.ID)
		}
	}
	return find(t, p, h.id), looking, rec.took()
}

// A login goes only to the server it is for, when it is looked for and when it is
// used. One that names no server is one for the public server. Where this machine is
// set up for another, one given to this tool has to say which of the two it is for.
func TestSurvey_ALoginGoesOnlyToItsServer(t *testing.T) {
	storedFor := func(token, address string) *detect.Item {
		it := &detect.Item{Form: "token", Credential: detect.Secret{"token": token}}
		if address != "" {
			it.Settings = map[string]string{"url": address}
		}
		return it
	}
	const foundElsewhere, storedElsewhere = "the credential found on this machine was given for another url", "the stored credential was given for another url"
	for _, h := range codeHosts() {
		at := func(address string) map[string]string { return map[string]string{detect.VarName(h.id, "url"): address} }
		own := func(token string) map[string]string { return map[string]string{detect.VarName(h.id, "token"): token} }
		setToken := "set " + detect.VarName(h.id, "token")
		setURL := "set " + detect.VarName(h.id, "url") + " to the url this credential is for, since this machine is set up for another one than " + h.public
		jobURL := "set " + detect.VarName(h.id, "url") + " to the url this credential is for, since " + h.jobVar + " names another one than " + h.public
		jobSays := "the token in " + h.tokenVar + " is not used, since it may be for the server in " + h.jobVar
		setBoth := "set " + detect.VarName(h.id, "url") + " and " + detect.VarName(h.id, "token")
		storedURL := "set " + detect.VarName(h.id, "url") + " to the url this credential is for, since the stored one is not " + h.public
		badURL := detect.VarName(h.id, "url") + " must be an https address with no path"
		bare := strings.TrimPrefix(h.public, "https://")
		ended := maps.Clone(h.corpLogin)
		for name, v := range ended {
			if v == "corp-token" {
				ended[name] = "ended-token"
			}
		}
		endedToCorp := strings.Replace(h.toCorp, "corp-token", "ended-token", 1)
		for _, c := range []struct {
			what             string
			vars             []map[string]string
			stored           *detect.Item
			looking, running string
			status           string
			says             []string
		}{
			{"a login", []map[string]string{h.login}, nil, h.toPublic, h.toPublic, detect.StatusReady, nil},
			{"a login, and its own server set", []map[string]string{h.login, at(h.public + "/")}, nil, h.toPublic, h.toPublic, detect.StatusReady, nil},
			{"a login, and another server set", []map[string]string{h.login, at(h.corp)}, nil, "", "", detect.StatusMissing, []string{foundElsewhere, setToken}},
			{"a login of another server", []map[string]string{h.corpLogin}, nil, h.toCorp, h.toCorp, detect.StatusReady, nil},
			{"a login of another server, and that one set", []map[string]string{h.corpLogin, at(strings.ToUpper(h.corp[:12]) + h.corp[12:] + "/")}, nil, h.toCorp, h.toCorp, detect.StatusReady, nil},
			{"a login of another server, and the public one set", []map[string]string{h.corpLogin, at(h.public)}, nil, h.toCorp, "", detect.StatusMissing, []string{foundElsewhere, setToken}},
			{"a stored one", nil, storedFor("public-token", ""), "", h.toPublic, detect.StatusReady, nil},
			{"a stored one, and another server set", []map[string]string{at(h.corp)}, storedFor("public-token", ""), "", "", detect.StatusMissing, []string{storedElsewhere, "connect " + h.id}},
			{"a stored one, and a login of another server", []map[string]string{h.corpLogin}, storedFor("public-token", ""), h.toCorp, h.toCorp, detect.StatusReady, []string{storedElsewhere}},
			{"a stored one that names the public server, and a login of another", []map[string]string{h.corpLogin}, storedFor("public-token", h.public), h.toCorp, h.toPublic, detect.StatusReady, nil},
			{"a stored one of another server, and a login", []map[string]string{h.login}, storedFor("corp-token", h.corp), "", h.toCorp, detect.StatusReady, nil},
			{"a job on another server", []map[string]string{h.job}, nil, "", "", detect.StatusMissing, []string{jobSays, setBoth}},
			{"a job on another server, and that one set", []map[string]string{h.job, at(h.corp)}, nil, "", "", detect.StatusMissing, []string{jobSays, setToken}},
			{"a job on another server that names it", []map[string]string{h.job, h.corpLogin}, nil, h.toCorp, h.toCorp, detect.StatusReady, nil},
			{"a job on the public server", []map[string]string{h.publicJob}, nil, h.toPublic, h.toPublic, detect.StatusReady, nil},
			{"a given one", []map[string]string{own("public-token")}, nil, "", h.toPublic, detect.StatusReady, nil},
			{"a given one, in a job on another server", []map[string]string{own("corp-token"), h.job}, nil, "", "", detect.StatusIncomplete, []string{jobURL}},
			{"a given one that names its server, in a job on another", []map[string]string{own("public-token"), at(h.public), h.job}, nil, "", h.toPublic, detect.StatusReady, nil},
			{"a given one, in a job on another server and with the public one named", []map[string]string{own("public-token"), h.job, h.publicHost}, nil, "corp-token to " + h.apiHost, h.toPublic, detect.StatusReady, nil},
			{"a stored one, in a job on another server", []map[string]string{h.job}, storedFor("corp-token", ""), "", "", detect.StatusMissing, []string{storedElsewhere}},
			{"a stored one that names its server, in a job on another", []map[string]string{h.job}, storedFor("public-token", h.public), "", h.toPublic, detect.StatusReady, nil},
			{"a given one, on a machine set up for another server", []map[string]string{own("corp-token"), h.corpHost}, nil, "", "", detect.StatusIncomplete, []string{setURL}},
			{"a given one, and a login of another server", []map[string]string{own("public-token"), h.corpLogin}, nil, h.toCorp, "", detect.StatusIncomplete, []string{setURL}},
			{"a given one, and a refused login of another server", []map[string]string{own("corp-token"), ended}, nil, endedToCorp, "", detect.StatusIncomplete, []string{setURL}},
			{"a given one that names its server, on a machine set up for another", []map[string]string{own("public-token"), at(h.public), h.corpHost}, nil, "", h.toPublic, detect.StatusReady, nil},
			{"a given one that names another server", []map[string]string{own("corp-token"), at(h.corp), h.corpHost}, nil, "", h.toCorp, detect.StatusReady, nil},
			{"a stored one, on a machine set up for another server", []map[string]string{h.corpHost}, storedFor("corp-token", ""), "", "", detect.StatusMissing, []string{storedElsewhere}},
			{"a stored one, on a machine set up for another server and with the public one set", []map[string]string{h.corpHost, at(h.public)}, storedFor("corp-token", ""), "", "", detect.StatusMissing, []string{storedElsewhere}},
			{"a given one, and a stored one of the public server, on a machine set up for another", []map[string]string{own("corp-token"), h.corpHost}, storedFor("public-token", h.public), "", "", detect.StatusIncomplete, []string{setURL}},
			{"a given one, and a stored one of the server that this machine is set up for", []map[string]string{own("corp-token"), h.corpHost}, storedFor("ended-token", h.corp), "", "", detect.StatusIncomplete, []string{setURL}},
			{"a given one, and a stored one of the public server", []map[string]string{own("public-token")}, storedFor("ended-token", h.public), "", h.toPublic, detect.StatusReady, nil},
			{"a given one, and a stored one of another server", []map[string]string{own("public-token")}, storedFor("corp-token", h.corp), "", "", detect.StatusIncomplete, []string{storedURL}},
			{"a given one, a login, and a stored one of another server", []map[string]string{own("public-token"), h.login}, storedFor("corp-token", h.corp), "", "", detect.StatusIncomplete, []string{storedURL}},
			{"a given one that names its server, and a stored one of another", []map[string]string{own("public-token"), at(h.public)}, storedFor("corp-token", h.corp), "", h.toPublic, detect.StatusReady, nil},
			{"a given one that names its server, and a stored one of that server", []map[string]string{own("corp-token"), at(h.corp)}, storedFor("ended-token", h.corp), "", h.toCorp, detect.StatusReady, nil},
			{"a given one, and a stored one of the public server, in a job on another", []map[string]string{own("corp-token"), h.job}, storedFor("public-token", h.public), "", "", detect.StatusIncomplete, []string{jobURL}},
			// An address that no run uses is told as such, and nothing is sent anywhere.
			{"a login, and an address that is none", []map[string]string{h.login, at(bare)}, nil, "", "", detect.StatusIncomplete, []string{badURL}},
			{"a login, and an address with a path", []map[string]string{h.login, at(h.corp + "/acme")}, nil, "", "", detect.StatusIncomplete, []string{badURL}},
			{"a stored one, and an address that is none", []map[string]string{at(bare)}, storedFor("public-token", h.public), "", "", detect.StatusIncomplete, []string{badURL}},
		} {
			t.Run(h.id+"/"+c.what, func(t *testing.T) {
				s, looking, running := h.survey(t, c.stored, nil, c.vars...)
				if looking != c.looking || running != c.running {
					t.Errorf("looking sent %q and the run %q, want %q and %q", looking, running, c.looking, c.running)
				}
				said := strings.Join(append(slices.Clone(s.Notes), s.Why), "; ")
				if s.Status != c.status || (len(c.says) == 0) != (said == "") {
					t.Errorf("status %q (%s), want %q", s.Status, said, c.status)
				}
				for _, want := range c.says {
					if !strings.Contains(said, want) {
						t.Errorf("it says %q, want %q in it", said, want)
					}
				}
			})
		}
	}
}

// A token in a variable may be for the server that another variable names, such as one
// of another tool. The login that the vendor's own tool keeps for a server is for that one.
func TestSurvey_ATokenThatMayBeForAnotherServer(t *testing.T) {
	for _, h := range codeHosts() {
		token := map[string]string{h.tokenVar: "corp-token"}
		for _, o := range h.others {
			name := o[0]
			t.Run(h.id+"/"+name+"="+o[1], func(t *testing.T) {
				other := map[string]string{name: o[1]}
				want := "the token in " + h.tokenVar + " is not used, since it may be for the server in " + name
				s, looking, running := h.survey(t, nil, map[string]string{h.program: "corp-token"}, token, other)
				if looking != "" || running != "" || s.Status != detect.StatusMissing || !strings.Contains(strings.Join(s.Notes, "; "), want) {
					t.Errorf("looking sent %q and the run %q, %s, notes %q", looking, running, s.Status, s.Notes)
				}
				s, looking, running = h.survey(t, nil, map[string]string{h.program: "public-token"}, other)
				if looking != h.toPublic || running != h.toPublic || s.Status != detect.StatusReady {
					t.Errorf("its own login: looking sent %q and the run %q, %s, notes %q", looking, running, s.Status, s.Notes)
				}
				// One that is given to this tool may be for that server too, whether or not the
				// vendor's own tool is logged in, and also when that login has ended.
				own := map[string]string{detect.VarName(h.id, "token"): "corp-token"}
				want = "set " + detect.VarName(h.id, "url") + " to the url this credential is for, since " + name + " names another one than " + h.public
				for _, login := range []string{"", "public-token", "ended-token"} {
					if s, _, running = h.survey(t, nil, map[string]string{h.program: login}, own, other); running != "" || s.Status != detect.StatusIncomplete || s.Why != want {
						t.Errorf("a given one, with the login %q: the run sent %q, %s (%s)", login, running, s.Status, s.Why)
					}
				}
				if s, looking, running = h.survey(t, nil, nil, token, other, h.corpLogin); looking != h.toCorp || running != h.toCorp {
					t.Errorf("a login whose server is named: looking sent %q and the run %q, %s, notes %q", looking, running, s.Status, s.Notes)
				}
			})
		}
	}
	for _, h := range codeHosts() {
		for _, o := range h.same {
			s, looking, running := h.survey(t, nil, nil, h.login, map[string]string{o[0]: o[1]})
			if looking != h.toPublic || running != h.toPublic || s.Status != detect.StatusReady || len(s.Notes) > 0 {
				t.Errorf("%s=%s: looking sent %q and the run %q, %s, notes %q", o[0], o[1], looking, running, s.Status, s.Notes)
			}
		}
	}
	// glab also prints a token of two other variables, for every server it is set up for.
	h := codeHosts()[0]
	for _, name := range []string{"GITLAB_ACCESS_TOKEN", "OAUTH_TOKEN"} {
		s, looking, running := h.survey(t, nil, map[string]string{h.program: "corp-token"}, map[string]string{name: "corp-token", "GITLAB_BASE_URL": "https://gitlab.corp.test/api/v4/"})
		if looking != "" || running != "" || !strings.Contains(strings.Join(s.Notes, "; "), "the token in "+name) {
			t.Errorf("%s: looking sent %q and the run %q, notes %q", name, looking, running, s.Notes)
		}
	}
}

// glab takes its server from more than one variable and else from its settings, where
// it writes the server of the first login itself. It also reads servers that this tool
// does not. A token for one of those goes nowhere.
func TestSurvey_GitLabServerOfGlab(t *testing.T) {
	h := codeHosts()[0]
	const refused = "the url found on this machine must be an https address with no path"
	settings := func(host string) map[string]string { return map[string]string{"glab config get host": host} }
	for _, c := range []struct {
		what, name, value string
		prints            map[string]string
		sent, status      string
		why               string
	}{
		{"another variable", "GITLAB_URI", "https://gitlab.corp.test", nil, h.toCorp, detect.StatusReady, ""},
		{"the last variable", "GL_HOST", "gitlab.corp.test", nil, h.toCorp, detect.StatusReady, ""},
		{"plain http", "GITLAB_HOST", "http://gitlab.corp.test", nil, "", detect.StatusIncomplete, refused},
		{"a path", "GITLAB_HOST", "https://corp.test/gitlab", nil, "", detect.StatusIncomplete, refused},
		{"no server", "GITLAB_HOST", "https://", nil, "", detect.StatusIncomplete, refused},
		{"its settings", "", "", settings("gitlab.corp.test\n"), h.toCorp, detect.StatusReady, ""},
		{"its settings, as a URL", "", "", settings("https://GitLab.corp.test/\n"), h.toCorp, detect.StatusReady, ""},
		{"its settings, plain http", "", "", settings("http://gitlab.corp.test\n"), "", detect.StatusIncomplete, refused},
		{"its settings, no server", "", "", settings("no host\nis set\n"), "", detect.StatusIncomplete, refused},
		{"its settings, in a job on the same server", "CI_SERVER_URL", "https://gitlab.corp.test", settings("gitlab.corp.test\n"), h.toCorp, detect.StatusReady, ""},
		{"a variable before its settings", "GITLAB_HOST", "gitlab.corp.test", settings("other.corp.test\n"), h.toCorp, detect.StatusReady, ""},
		{"its settings name gitlab.com", "", "", settings("gitlab.com\n"), "corp-token to gitlab.com", detect.StatusReady, ""},
		{"its settings name none", "", "", settings("\n"), "corp-token to gitlab.com", detect.StatusReady, ""},
	} {
		t.Run(c.what, func(t *testing.T) {
			s, looking, running := h.survey(t, nil, c.prints, map[string]string{"GITLAB_TOKEN": "corp-token", c.name: c.value})
			if looking != c.sent || running != c.sent {
				t.Errorf("looking sent %q and the run %q, want %q", looking, running, c.sent)
			}
			if s.Status != c.status || s.Why != c.why {
				t.Errorf("%s (%s), want %s (%s)", s.Status, s.Why, c.status, c.why)
			}
		})
	}
}

// The server in glab's settings counts for a login that glab keeps and for a token that
// is given to this tool too.
func TestSurvey_GlabIsSetUpForAnotherServer(t *testing.T) {
	h := codeHosts()[0]
	prints := map[string]string{"glab config get host": "gitlab.corp.test\n", "glab config get token --host gitlab.corp.test": "corp-token\n"}
	if s, looking, running := h.survey(t, nil, prints); looking != h.toCorp || running != h.toCorp || s.Status != detect.StatusReady {
		t.Errorf("its own login: looking sent %q and the run %q, %s, notes %q", looking, running, s.Status, s.Notes)
	}
	own := map[string]string{"TRUSTABL_GITLAB_TOKEN": "public-token"}
	s, _, running := h.survey(t, nil, prints, own)
	if running != "" || s.Status != detect.StatusIncomplete || !strings.HasPrefix(s.Why, "set TRUSTABL_GITLAB_URL ") {
		t.Errorf("a token given to this tool: the run sent %q, %s (%s)", running, s.Status, s.Why)
	}
	if s, _, running = h.survey(t, nil, prints, own, map[string]string{"TRUSTABL_GITLAB_URL": h.public}); running != h.toPublic || s.Status != detect.StatusReady {
		t.Errorf("one that names its server: the run sent %q, %s (%s)", running, s.Status, s.Why)
	}
	// In a job on another server than that one, a token in a variable may be for either.
	job := map[string]string{"GITLAB_TOKEN": "public-token", "GITLAB_CI": "true", "CI_SERVER_URL": h.public}
	if s, looking, running := h.survey(t, nil, prints, job); looking != "" || running != "" || s.Status != detect.StatusMissing {
		t.Errorf("a job on another server: looking sent %q and the run %q, %s", looking, running, s.Status)
	}
}

// glab that is here and cannot be asked, as in an elevated run, may be set up for another
// server. A token in a variable then stays here, and the variables to set hold the server.
func TestSurvey_GlabDoesNotAnswer(t *testing.T) {
	h := codeHosts()[0]
	silent := map[string]string{"glab version": ""}
	token := map[string]string{"GITLAB_TOKEN": "corp-token"}
	s, looking, running := h.survey(t, nil, silent, token)
	if looking != "" || running != "" || s.Status != detect.StatusMissing {
		t.Errorf("looking sent %q and the run %q, %s", looking, running, s.Status)
	}
	if !hasNote(s, "the token in GITLAB_TOKEN is not used, since glab did not say which server it is for") {
		t.Errorf("notes %q", s.Notes)
	}
	const set = "set TRUSTABL_GITLAB_TOKEN (and TRUSTABL_GITLAB_URL for another server than https://gitlab.com)"
	if s.Why != set {
		t.Errorf("why %q, want %q", s.Why, set)
	}
	if s, _, _ = h.survey(t, nil, silent); s.Why != set {
		t.Errorf("with no token at all: why %q, want %q", s.Why, set)
	}
	if _, looking, running = h.survey(t, nil, silent, token, h.corpHost); looking != h.toCorp || running != h.toCorp {
		t.Errorf("with the server in a variable: looking sent %q and the run %q", looking, running)
	}
	// What was given to this tool without an address is for the public server, as ever.
	if s, _, running = h.survey(t, nil, silent, map[string]string{"TRUSTABL_GITLAB_TOKEN": "public-token"}); running != h.toPublic {
		t.Errorf("a token given to this tool: the run sent %q, %s (%s)", running, s.Status, s.Why)
	}
}

// damaged is a keychain that holds something for every source and can read none of it.
type damaged struct{ detect.Keyring }

func (damaged) Get(string) (detect.Item, error) { return detect.Item{}, detect.ErrItemDamaged }

// What is stored may name another server. While it cannot be read, a login found on this
// machine is neither used nor checked, unless a variable says which server is meant.
func TestSurvey_StoredAddressCannotBeRead(t *testing.T) {
	const why = "the credential found on this machine is not used, since the stored url cannot be read"
	for _, h := range codeHosts() {
		at := func(address string) map[string]string { return map[string]string{detect.VarName(h.id, "url"): address} }
		for what, kr := range map[string]detect.Keyring{"locked": detecttest.LockedKeyring(h.id), "damaged": damaged{detecttest.MockKeyring(t)}} {
			for _, login := range []map[string]string{h.login, h.corpLogin} {
				if s, looking, running := h.surveyWith(t, kr, nil, nil, login); looking != "" || running != "" || s.Status != detect.StatusMissing || !hasNote(s, why) {
					t.Errorf("%s, %s: looking sent %q and the run %q, %s, notes %q", h.id, what, looking, running, s.Status, s.Notes)
				}
			}
			if s, looking, running := h.surveyWith(t, kr, nil, nil, h.login, at(h.public)); looking != h.toPublic || running != h.toPublic || s.Status != detect.StatusReady {
				t.Errorf("%s, %s, with the server set: looking sent %q and the run %q, %s, notes %q", h.id, what, looking, running, s.Status, s.Notes)
			}
			if s, looking, running := h.surveyWith(t, kr, nil, nil, h.corpLogin, at(h.corp)); looking != h.toCorp || running != h.toCorp || s.Status != detect.StatusReady {
				t.Errorf("%s, %s, with the other server set: looking sent %q and the run %q, %s, notes %q", h.id, what, looking, running, s.Status, s.Notes)
			}
		}
		// Another source's item says nothing about this one.
		if _, looking, _ := h.surveyWith(t, detecttest.LockedKeyring("okta"), nil, nil, h.login); looking != h.toPublic {
			t.Errorf("%s, with another source's item locked: looking sent %q", h.id, looking)
		}
	}
}

// An enterprise with data residency is at SUBDOMAIN.ghe.com, and its API at
// api.SUBDOMAIN.ghe.com. A credential for it goes to that API and nowhere else.
func TestSurvey_GitHubDataResidency(t *testing.T) {
	h := codeHosts()[1]
	const sent = "corp-token to api.corp.ghe.com"
	for _, host := range []string{"corp.ghe.com", "https://Corp.GHE.com/", "api.corp.ghe.com"} {
		for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
			s, looking, running := h.survey(t, nil, nil, map[string]string{"GH_HOST": host, name: "corp-token", "GH_ENTERPRISE_TOKEN": "other-token"})
			if looking != sent || running != sent || s.Status != detect.StatusReady {
				t.Errorf("%s in GH_HOST, %s: looking sent %q and the run %q, %s (%s)", host, name, looking, running, s.Status, s.Why)
			}
		}
	}
	// An address that only looks like one is a company's own server to gh, and to us.
	for _, host := range []string{"ghe.com", "corpghe.com", "corp.ghe.com.example.test"} {
		login := map[string]string{"GH_HOST": host, "GH_TOKEN": "public-token"}
		if s, looking, running := h.survey(t, nil, nil, login); looking != "" || running != "" {
			t.Errorf("%s in GH_HOST: looking sent %q and the run %q, %s", host, looking, running, s.Status)
		}
	}
	own := map[string]string{"TRUSTABL_GITHUB_URL": "https://corp.ghe.com", "TRUSTABL_GITHUB_TOKEN": "corp-token"}
	if s, _, running := h.survey(t, nil, nil, own); running != sent || s.Status != detect.StatusReady {
		t.Errorf("an own address and token: the run sent %q, %s (%s)", running, s.Status, s.Why)
	}
	// In a job that runs there, the job's token stays where it is, as in any job of a
	// company's server.
	job := map[string]string{"GITHUB_TOKEN": "corp-token", "GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://corp.ghe.com", "GITHUB_API_URL": "https://api.corp.ghe.com"}
	if s, looking, running := h.survey(t, nil, nil, job); looking != "" || running != "" {
		t.Errorf("a job there: looking sent %q and the run %q, %s", looking, running, s.Status)
	}
}

// GH_HOST names the server in whatever form it has. A credential for it goes there or
// nowhere.
func TestSurvey_GitHubServerOfGH(t *testing.T) {
	h := codeHosts()[1]
	const refused = "the url found on this machine must be an https address with no path"
	for _, c := range []struct{ host, sent, status, why string }{
		{"https://ghe.corp.test", "corp-token to ghe.corp.test", detect.StatusReady, ""},
		{"ghe.corp.test:8443", "corp-token to ghe.corp.test:8443", detect.StatusReady, ""},
		{"http://ghe.corp.test", "", detect.StatusIncomplete, refused},
		{"ghe.corp.test/github", "", detect.StatusIncomplete, refused},
	} {
		login := map[string]string{"GH_HOST": c.host, "GH_ENTERPRISE_TOKEN": "corp-token", "GH_TOKEN": "public-token"}
		s, looking, running := h.survey(t, nil, nil, login)
		if looking != c.sent || running != c.sent || s.Status != c.status || s.Why != c.why {
			t.Errorf("%s: looking sent %q and the run %q, %s (%s)", c.host, looking, running, s.Status, s.Why)
		}
		// The ones that are for github.com, and the login that gh keeps for it, stay here.
		delete(login, "GH_ENTERPRISE_TOKEN")
		if s, looking, running = h.survey(t, nil, map[string]string{h.program: "public-token"}, login); looking != "" || running != "" {
			t.Errorf("%s, and a login of github.com: looking sent %q and the run %q, %s", c.host, looking, running, s.Status)
		}
		for what, own := range map[string]map[string]string{
			"a token": {"TRUSTABL_GITHUB_TOKEN": "corp-token"},
			"an App":  {"TRUSTABL_GITHUB_APP_ID": "12", "TRUSTABL_GITHUB_PRIVATE_KEY": "corp-key"},
		} {
			s, looking, running = h.survey(t, nil, nil, own, map[string]string{"GH_HOST": c.host})
			if looking != "" || running != "" || s.Status != detect.StatusIncomplete || !strings.HasPrefix(s.Why, "set TRUSTABL_GITHUB_URL to the url this credential is for") {
				t.Errorf("%s, and %s given: looking sent %q and the run %q, %s (%s)", c.host, what, looking, running, s.Status, s.Why)
			}
		}
	}
	for _, host := range []string{"https://github.com", "GitHub.com", " github.com ", "", "  "} {
		if s, looking, running := h.survey(t, nil, nil, map[string]string{"GH_TOKEN": "public-token", "GH_HOST": host}); looking != h.toPublic || running != h.toPublic {
			t.Errorf("%q: looking sent %q and the run %q, %s", host, looking, running, s.Status)
		}
	}
}
