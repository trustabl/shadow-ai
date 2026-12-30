package detect_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/agentcore"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/connectors/ecs"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
)

// The AWS sources are the ones that can read with no credential given: the
// AWS default credential chain finds one. These tests use the real ECS source,
// so its own Detect and Spec are what is checked.

const (
	ecsRegions = "TRUSTABL_CLOUD_ECS_REGIONS"
	ecsKeyID   = "TRUSTABL_CLOUD_ECS_ACCESS_KEY_ID"
	ecsSecret  = "TRUSTABL_CLOUD_ECS_SECRET_ACCESS_KEY"
	awsChain   = "AWS default credential chain"
	exampleKey = "AKIAEXAMPLE000000001"
)

func awsMachine(vars map[string]string, config string) detecttest.Machine {
	m := detecttest.Machine{GOOS: "linux", Home: "/home/dana", Vars: map[string]string{}, Files: map[string][]byte{}}
	for k, v := range vars {
		m.Vars[k] = v
	}
	if config != "" {
		// The prober joins the path for the system the test runs on, and
		// Detect reads it with slashes.
		m.Files["/home/dana/.aws/config"] = []byte(config)
		m.Files[filepath.Join("/home/dana", ".aws", "config")] = []byte(config)
	}
	return m
}

func TestSurvey_AWSCredentials(t *testing.T) {
	const config = "[default]\nregion = us-east-1\n"
	const (
		ready, missing, incomplete = detect.StatusReady, detect.StatusMissing, detect.StatusIncomplete
		notNamed, notDetected      = detect.StatusNotNamed, detect.StatusNotDetected
	)
	cases := []struct {
		name   string
		vars   map[string]string
		config string
		item   *detect.Item
		// The status when a person runs it, when nobody can be asked (--yes
		// or CI), and when the source is named with --only.
		attended, unattended, named string
		// origin and from are those of a connected source.
		origin detect.Origin
		from   string
	}{
		{name: "nothing set up", attended: notDetected, unattended: notDetected, named: notDetected},
		{name: "a region and no sign of AWS", vars: map[string]string{"AWS_REGION": "us-east-1"},
			attended: notDetected, unattended: notDetected, named: notDetected},

		{name: "own regions variable", vars: map[string]string{ecsRegions: "us-east-1"},
			attended: ready, unattended: ready, named: ready, origin: detect.OriginAmbient, from: awsChain},
		{name: "own regions variable and a task role", vars: map[string]string{ecsRegions: "us-east-1", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": "/v2/x"},
			attended: ready, unattended: ready, named: ready, origin: detect.OriginAmbient, from: awsChain},
		{name: "own regions variable and a profile", vars: map[string]string{ecsRegions: "us-east-1", "AWS_PROFILE": "ops"},
			attended: ready, unattended: ready, named: ready, origin: detect.OriginAmbient, from: awsChain},
		{name: "keychain item with regions and no key", item: &detect.Item{Form: "access_key", Settings: map[string]string{"regions": "us-east-1"}},
			attended: ready, unattended: ready, named: ready, origin: detect.OriginAmbient, from: awsChain},

		{name: "task role", vars: map[string]string{"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": "/v2/x", "AWS_REGION": "us-east-1"},
			attended: missing, unattended: notNamed, named: ready, origin: detect.OriginFound, from: awsChain},
		{name: "pod identity", vars: map[string]string{"AWS_CONTAINER_CREDENTIALS_FULL_URI": "http://127.0.0.1/", "AWS_REGION": "us-east-1"},
			attended: missing, unattended: notNamed, named: ready, origin: detect.OriginFound, from: awsChain},
		{name: "web identity", vars: map[string]string{"AWS_WEB_IDENTITY_TOKEN_FILE": "/var/run/token", "AWS_REGION": "us-east-1"},
			attended: missing, unattended: notNamed, named: ready, origin: detect.OriginFound, from: awsChain},
		{name: "profile", vars: map[string]string{"AWS_PROFILE": "ops", "AWS_DEFAULT_REGION": "us-east-1"},
			attended: missing, unattended: notNamed, named: ready, origin: detect.OriginFound, from: awsChain},
		{name: "config file only", config: config,
			attended: missing, unattended: notNamed, named: ready, origin: detect.OriginFound, from: awsChain},
		{name: "task role with no region", vars: map[string]string{"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": "/v2/x"},
			attended: missing, unattended: missing, named: missing},
		{name: "own role and no region", vars: map[string]string{"TRUSTABL_CLOUD_ECS_ROLE_ARN": "arn:aws:iam::111122223333:role/reader"},
			attended: missing, unattended: missing, named: missing},
		{name: "own region that is not one", vars: map[string]string{ecsRegions: "nowhere"},
			attended: incomplete, unattended: incomplete, named: incomplete},

		{name: "half of an own key", vars: map[string]string{ecsRegions: "us-east-1", ecsKeyID: exampleKey, "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": "/v2/x"},
			attended: incomplete, unattended: incomplete, named: incomplete},
		{name: "the other half of an own key", vars: map[string]string{ecsRegions: "us-east-1", ecsSecret: "x"},
			attended: incomplete, unattended: incomplete, named: incomplete},
		{name: "half of a found key", vars: map[string]string{ecsRegions: "us-east-1", "AWS_ACCESS_KEY_ID": exampleKey, "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": "/v2/x"},
			attended: incomplete, unattended: incomplete, named: incomplete},
		{name: "own key", vars: map[string]string{ecsRegions: "us-east-1", ecsKeyID: exampleKey, ecsSecret: "x"},
			attended: ready, unattended: ready, named: ready, origin: detect.OriginEnv, from: ecsKeyID + ", " + ecsSecret},
		{name: "found key and own regions variable", vars: map[string]string{ecsRegions: "us-east-1", "AWS_ACCESS_KEY_ID": exampleKey, "AWS_SECRET_ACCESS_KEY": "x"},
			attended: ready, unattended: notNamed, named: ready, origin: detect.OriginFound, from: "AWS_ACCESS_KEY_ID"},
		{name: "found key under its other name", vars: map[string]string{ecsRegions: "us-east-1", "AWS_ACCESS_KEY": exampleKey, "AWS_SECRET_KEY": "x"},
			attended: ready, unattended: notNamed, named: ready, origin: detect.OriginFound, from: "AWS_ACCESS_KEY"},
		{name: "found session token alone", vars: map[string]string{ecsRegions: "us-east-1", "AWS_SESSION_TOKEN": "x"},
			attended: incomplete, unattended: incomplete, named: incomplete},
		{name: "found key", vars: map[string]string{"AWS_REGION": "us-east-1", "AWS_ACCESS_KEY_ID": exampleKey, "AWS_SECRET_ACCESS_KEY": "x"},
			attended: ready, unattended: notNamed, named: ready, origin: detect.OriginFound, from: "AWS_ACCESS_KEY_ID"},
		{name: "keychain item with a key", item: &detect.Item{Form: "access_key", Settings: map[string]string{"regions": "us-east-1"},
			Credential: detect.Secret{"access_key_id": exampleKey, "secret_access_key": "x"}},
			attended: ready, unattended: ready, named: ready, origin: detect.OriginKeychain, from: "OS keychain"},
	}
	modes := []struct {
		name          string
		yes, ci, only bool
	}{
		{name: "attended"}, {name: "yes", yes: true}, {name: "ci", ci: true},
		{name: "only", only: true}, {name: "yes only", yes: true, only: true}, {name: "ci only", ci: true, only: true},
	}
	for _, c := range cases {
		for _, mode := range modes {
			t.Run(c.name+"/"+mode.name, func(t *testing.T) {
				m := awsMachine(c.vars, c.config)
				if mode.ci {
					m.Vars["CI"] = "true"
				}
				o := opts(t, registry(t, ecs.New()), m)
				o.Yes = mode.yes
				want := c.attended
				if mode.yes || mode.ci {
					want = c.unattended
				}
				if mode.only {
					want = c.named
					o.Only, o.Named = []string{ecs.ID}, []string{ecs.ID}
				}
				if c.item != nil {
					if err := o.Keyring.Set(ecs.ID, *c.item); err != nil {
						t.Fatal(err)
					}
				}
				p, err := detect.Survey(context.Background(), o)
				if err != nil {
					t.Fatal(err)
				}
				s := find(t, p, ecs.ID)
				if s.Status != want {
					t.Fatalf("status %q (%s), want %q", s.Status, s.Why, want)
				}
				if got := len(p.Jobs()); (want == ready) != (got == 1) {
					t.Errorf("%d jobs with status %q", got, s.Status)
				}
				if strings.Contains(s.Why, exampleKey) {
					t.Error("the reason holds a value")
				}
				if want != ready {
					return
				}
				if s.Origin != c.origin || s.From != c.from {
					t.Errorf("origin %q from %q, want %q from %q", s.Origin, s.From, c.origin, c.from)
				}
				if s.Borrowed() != (c.origin == detect.OriginFound) {
					t.Errorf("borrowed = %v with origin %q", s.Borrowed(), s.Origin)
				}
				if s.From == awsChain && len(s.Credential) != 0 {
					t.Error("the chain came with a credential")
				}
			})
		}
	}
}

// A source that waits for a yes says what to set, by name.
func TestSurvey_AWSSaysWhatToSet(t *testing.T) {
	for name, m := range map[string]detecttest.Machine{
		"config file only": awsMachine(nil, "[default]\nregion = us-east-1\n"),
		"no region":        awsMachine(map[string]string{"AWS_PROFILE": "ops"}, ""),
	} {
		p, err := detect.Survey(context.Background(), opts(t, registry(t, ecs.New()), m))
		if err != nil {
			t.Fatal(err)
		}
		s := find(t, p, ecs.ID)
		if !strings.Contains(s.Why, ecsRegions) || s.From != "" || s.Origin != "" {
			t.Errorf("%s: why %q, origin %q, from %q", name, s.Why, s.Origin, s.From)
		}
	}
}

// Both AWS sources, and only they, may run with no credential.
func TestAmbient_OnlyTheAWSSources(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range reg.All() {
		want := ""
		if id := c.Info().ID; id == ecs.ID || id == agentcore.ID {
			want = awsChain
		}
		if got := c.Info().Spec.Ambient; got != want {
			t.Errorf("%s: Ambient = %q, want %q", c.Info().ID, got, want)
		}
	}
}

// lostKeyring has a keychain that is there and does not give the item.
type lostKeyring struct {
	detect.Keyring
	err error
}

func (k lostKeyring) Get(string) (detect.Item, error) { return detect.Item{}, k.err }

// A stored item that cannot be read may hold a key, so the chain never stands
// in for it.
func TestSurvey_AWSUnreadableItemIsNotPassedOver(t *testing.T) {
	for _, lost := range []error{detect.ErrItemDamaged, detect.ErrKeychainTimeout, detect.ErrNoKeychain} {
		o := opts(t, registry(t, ecs.New()), awsMachine(map[string]string{ecsRegions: "us-east-1"}, ""))
		o.Keyring, o.Yes = lostKeyring{o.Keyring, lost}, true
		p, err := detect.Survey(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		s := find(t, p, ecs.ID)
		if s.Status != detect.StatusIncomplete || len(p.Jobs()) != 0 || !strings.Contains(s.Why, "keychain") && !strings.Contains(s.Why, "stored credential") {
			t.Errorf("%v: %q (%s), %d jobs", lost, s.Status, s.Why, len(p.Jobs()))
		}
	}
}

// A source the person skipped is not asked about again, so it is not told to
// wait for the question.
func TestSurvey_AWSSkippedIsNotToldToSayYes(t *testing.T) {
	o := opts(t, registry(t, ecs.New()), awsMachine(nil, "[default]\nregion = us-east-1\n"))
	if err := o.Store.MarkSkipped(ecs.ID); err != nil {
		t.Fatal(err)
	}
	p, err := detect.Survey(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if why := find(t, p, ecs.ID).Why; strings.Contains(why, "say yes") || !strings.Contains(why, ecsRegions+" or name the source with --only") {
		t.Errorf("why %q", why)
	}
}

const (
	ecsAnnounce = "New: Amazon ECS detected. Connecting it adds agents.\n"
	ecsOffer    = "Amazon ECS detected. It needs no key here: it can read with the AWS default credential chain, which uses the role or profile this machine has.\n"
)

// On a person's own machine the chain is offered, never used unasked, and no
// key is asked for. A yes is remembered in the keychain.
func TestPrepare_AWSAsksBeforeUsingTheChain(t *testing.T) {
	o := opts(t, registry(t, ecs.New()), awsMachine(nil, "[default]\nregion = us-east-1\n"))
	term := detecttest.NewTerminal(t).Line("y").Line("")
	p := prep(t, o, term)
	want := ecsAnnounce + ecsOffer + "  Use it? [y/N]: y\n  regions [us-east-1]: \nStored in the OS keychain.\n"
	if got := term.Transcript(); got != want {
		t.Fatalf("transcript:\n%s", got)
	}
	s := find(t, p, ecs.ID)
	if s.Status != detect.StatusReady || s.Origin != detect.OriginAmbient || len(p.Jobs()) != 1 {
		t.Errorf("source: %s %s, %d jobs", s.Status, s.Origin, len(p.Jobs()))
	}
	again := detecttest.NewTerminal(t)
	if p = prep(t, o, again); again.Transcript() != "" || find(t, p, ecs.ID).Status != detect.StatusReady {
		t.Errorf("second run: %q, said %q", find(t, p, ecs.ID).Status, again.Transcript())
	}
}

// Where no keychain can keep a credential, connect is no help later.
func TestPrepare_SkipWithNoKeychainNamesTheVariables(t *testing.T) {
	for _, c := range []struct {
		reg     *connector.Registry
		machine detecttest.Machine
		term    *detecttest.Terminal
		want    string
	}{
		{registry(t, oktaFake()), oktaMachine(nil), detecttest.NewTerminal(t).Secret(""), "TRUSTABL_OKTA_DOMAIN and TRUSTABL_OKTA_TOKEN"},
		{registry(t, ecs.New()), awsMachine(nil, "[default]\nregion = us-east-1\n"), detecttest.NewTerminal(t).Line("n"), ecsRegions},
	} {
		o := opts(t, c.reg, c.machine)
		o.Keyring = detecttest.BrokenKeyring(t, errors.New("down"))
		prep(t, o, c.term)
		if want := "\nSkipped. To add it later, set " + c.want + "\n"; !strings.HasSuffix(c.term.Transcript(), want) {
			t.Errorf("want %q at the end of:\n%s", want, c.term.Transcript())
		}
	}
}

func TestPrepare_AWSChainRefused(t *testing.T) {
	for _, answer := range []string{"", "n", "what"} {
		o := opts(t, registry(t, ecs.New()), awsMachine(nil, "[default]\nregion = us-east-1\n"))
		term := detecttest.NewTerminal(t).Line(answer)
		p := prep(t, o, term)
		if !strings.HasSuffix(term.Transcript(), "\nSkipped. To add it later: trustabl-discover connect cloud-ecs\n") {
			t.Errorf("%q: transcript:\n%s", answer, term.Transcript())
		}
		if !o.Store.Skipped(ecs.ID) || len(p.Jobs()) != 0 {
			t.Errorf("%q: skipped %v, %d jobs", answer, o.Store.Skipped(ecs.ID), len(p.Jobs()))
		}
	}
}

func TestPrepare_AWSChainEndOfInput(t *testing.T) {
	o := opts(t, registry(t, ecs.New()), awsMachine(nil, "[default]\nregion = us-east-1\n"))
	p := prep(t, o, detecttest.NewTerminal(t).EOF())
	if o.Store.Skipped(ecs.ID) || len(p.Jobs()) != 0 {
		t.Error("the end of input counted as an answer")
	}
}

func TestPrepare_AWSChainWithoutKeychain(t *testing.T) {
	o := opts(t, registry(t, ecs.New()), awsMachine(map[string]string{"AWS_PROFILE": "ops"}, ""))
	o.Keyring = detecttest.BrokenKeyring(t, errors.New("down"))
	term := detecttest.NewTerminal(t).Line("yes").Line("eu-west-1")
	p := prep(t, o, term)
	if !strings.HasSuffix(term.Transcript(), "used for this run only. Set "+ecsRegions+" to keep it.\n") {
		t.Fatalf("transcript:\n%s", term.Transcript())
	}
	if jobs := p.Jobs(); len(jobs) != 1 || jobs[0].Settings["regions"] != "eu-west-1" || jobs[0].Settings["profile"] != "ops" || len(jobs[0].Credential) != 0 {
		t.Errorf("jobs: %+v", jobs)
	}
}

// A source that is set up is not asked about, and the person is told what it
// reads with.
func TestPrepare_AWSSetUpIsNotAsked(t *testing.T) {
	o := opts(t, registry(t, ecs.New()), awsMachine(map[string]string{ecsRegions: "us-east-1", "AWS_PROFILE": "ops"}, ""))
	term := detecttest.NewTerminal(t)
	p := prep(t, o, term)
	if want := strings.TrimSuffix(ecsAnnounce, "\n") + " It uses the AWS default credential chain.\n"; term.Transcript() != want {
		t.Errorf("transcript:\n%s", term.Transcript())
	}
	if find(t, p, ecs.ID).Status != detect.StatusReady {
		t.Error("not ready")
	}
}
