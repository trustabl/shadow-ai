package detect_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connectors/agentcore"
	"github.com/trustabl/shadow-ai/connectors/ecs"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
)

// The AWS sources as the Docker image has them: they read with an IAM role
// only. These tests use the real ECS source, as those of the default chain do.

const (
	awsRole  = "IAM role of this task, pod or instance"
	taskRole = "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI"
)

// surveyRole surveys the ECS source with roles only, and fails when it opens a
// file.
func surveyRole(t *testing.T, m detecttest.Machine, change func(*detect.Options)) (*detect.Plan, detect.Source) {
	t.Helper()
	o := opts(t, registry(t, ecs.NewRolesOnly()), m)
	o.Machine.ReadFile = func(path string) ([]byte, error) {
		t.Errorf("%s was opened", path)
		return nil, errors.New("not here")
	}
	if change != nil {
		change(&o)
	}
	p, err := detect.Survey(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	return p, find(t, p, ecs.ID)
}

// modes are how a source is run: by a person, with nobody to ask, and named.
var modes = map[string]func(*detect.Options){
	"attended": func(*detect.Options) {},
	"yes":      func(o *detect.Options) { o.Yes = true },
	"only":     func(o *detect.Options) { o.Only, o.Named = []string{ecs.ID}, []string{ecs.ID} },
}

func TestSurvey_AWSRolesOnly(t *testing.T) {
	const (
		ready, missing, incomplete = detect.StatusReady, detect.StatusMissing, detect.StatusIncomplete
		notNamed, notDetected      = detect.StatusNotNamed, detect.StatusNotDetected
	)
	for _, c := range []struct {
		name                  string
		vars                  map[string]string
		attended, yes, named_ string
		origin                detect.Origin
	}{
		{name: "nothing set up", attended: notDetected, yes: notDetected, named_: notDetected},
		{name: "a region and no sign of a role", vars: map[string]string{"AWS_REGION": "us-east-1"},
			attended: notDetected, yes: notDetected, named_: notDetected},
		// An instance role has no variable, so the regions are all there is.
		{name: "own regions variable", vars: map[string]string{ecsRegions: "us-east-1"},
			attended: ready, yes: ready, named_: ready, origin: detect.OriginAmbient},
		{name: "own regions variable and a role on top", vars: map[string]string{ecsRegions: "us-east-1", taskRole: "/v2/x",
			"TRUSTABL_CLOUD_ECS_ROLE_ARN": "arn:aws:iam::111122223333:role/reader", "TRUSTABL_CLOUD_ECS_EXTERNAL_ID": "ext-7"},
			attended: ready, yes: ready, named_: ready, origin: detect.OriginAmbient},
		{name: "variables that are set and empty", vars: map[string]string{ecsRegions: "us-east-1", ecsKeyID: "", "AWS_ACCESS_KEY_ID": " ", "AWS_PROFILE": ""},
			attended: ready, yes: ready, named_: ready, origin: detect.OriginAmbient},
		{name: "task role", vars: map[string]string{taskRole: "/v2/x", "AWS_REGION": "us-east-1"},
			attended: missing, yes: notNamed, named_: ready, origin: detect.OriginFound},
		{name: "pod identity", vars: map[string]string{"AWS_CONTAINER_CREDENTIALS_FULL_URI": "http://169.254.170.23/v1/credentials", "AWS_REGION": "us-east-1"},
			attended: missing, yes: notNamed, named_: ready, origin: detect.OriginFound},
		{name: "web identity", vars: map[string]string{"AWS_WEB_IDENTITY_TOKEN_FILE": "/var/run/token", "AWS_DEFAULT_REGION": "us-east-1"},
			attended: missing, yes: notNamed, named_: ready, origin: detect.OriginFound},
		{name: "task role with no region", vars: map[string]string{taskRole: "/v2/x"},
			attended: missing, yes: missing, named_: missing},
		{name: "own region that is not one", vars: map[string]string{ecsRegions: "nowhere"},
			attended: incomplete, yes: incomplete, named_: incomplete},
	} {
		for mode, change := range modes {
			t.Run(c.name+"/"+mode, func(t *testing.T) {
				p, s := surveyRole(t, awsMachine(c.vars, ""), change)
				want := map[string]string{"attended": c.attended, "yes": c.yes, "only": c.named_}[mode]
				if s.Status != want || len(s.NotAllowed) != 0 {
					t.Fatalf("status %q (%s), want %q; not allowed: %v", s.Status, s.Why, want, s.NotAllowed)
				}
				if got := len(p.Jobs()); (want == ready) != (got == 1) {
					t.Errorf("%d jobs with status %q", got, s.Status)
				}
				if strings.Contains(strings.ToLower(s.Why), "key") || strings.Contains(s.Why, "profile") {
					t.Errorf("the reason names a key: %s", s.Why)
				}
				if want == ready && (s.Origin != c.origin || s.From != awsRole || len(s.Credential) != 0) {
					t.Errorf("origin %q from %q with %d fields, want %q from the role", s.Origin, s.From, len(s.Credential), c.origin)
				}
			})
		}
	}
}

// Whatever holds a key or a profile stops the source, however it is run and
// with a role there or not: the role never stands in for what a person gave.
// The source names what was given and never a value, and opens no file.
func TestSurvey_AWSRolesOnlyTakesNoKey(t *testing.T) {
	const value = "do-not-show-0001"
	names := []string{ecsKeyID, ecsSecret, "TRUSTABL_CLOUD_ECS_SESSION_TOKEN", "TRUSTABL_CLOUD_ECS_PROFILE",
		"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY", "AWS_SESSION_TOKEN",
		"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_SHARED_CREDENTIALS_FILE", "AWS_CONFIG_FILE",
		"~/.aws/credentials", "~/.aws/config"}
	setUp := map[string]map[string]string{
		"alone":         {},
		"with a region": {ecsRegions: "us-east-1"},
		"with a role":   {ecsRegions: "us-east-1", taskRole: "/v2/x"},
	}
	for _, name := range names {
		for with, vars := range setUp {
			for mode, change := range modes {
				t.Run(name+"/"+with+"/"+mode, func(t *testing.T) {
					m := awsMachine(vars, "")
					if file, ok := strings.CutPrefix(name, "~/"); ok {
						m.Files[filepath.Join("/home/dana", filepath.FromSlash(file))] = []byte(value)
					} else {
						m.Vars[name] = value
					}
					p, s := surveyRole(t, m, change)
					if s.Status != detect.StatusNotAllowed || len(p.Jobs()) != 0 {
						t.Fatalf("status %q (%s), %d jobs", s.Status, s.Why, len(p.Jobs()))
					}
					if !slices.Equal(s.NotAllowed, []string{name}) {
						t.Errorf("not allowed: %v", s.NotAllowed)
					}
					if want := name + " cannot be used: this image reads AWS with an IAM role only"; s.Why != want {
						t.Errorf("why %q, want %q", s.Why, want)
					}
					if s.Origin != "" || s.From != "" || len(s.Credential) != 0 || strings.Contains(fmt.Sprintf("%+v", s), value) {
						t.Errorf("the source holds what was given: %+v", s)
					}
				})
			}
		}
	}

	// More than one is named once each, in one sentence.
	_, s := surveyRole(t, awsMachine(map[string]string{ecsKeyID: value, "AWS_ACCESS_KEY_ID": value, "AWS_SECRET_ACCESS_KEY": value}, ""), nil)
	if want := ecsKeyID + ", AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY cannot be used: this image reads AWS with an IAM role only"; s.Why != want {
		t.Errorf("why %q, want %q", s.Why, want)
	}
}

// A keychain item with a key or a profile counts too. One with the regions
// alone does not.
func TestSurvey_AWSRolesOnlyStoredItem(t *testing.T) {
	regions := map[string]string{"regions": "us-east-1"}
	for name, c := range map[string]struct {
		item   detect.Item
		status string
	}{
		"a key":           {detect.Item{Form: "access_key", Settings: regions, Credential: detect.Secret{"access_key_id": exampleKey, "secret_access_key": "x"}}, detect.StatusNotAllowed},
		"a profile":       {detect.Item{Form: "access_key", Settings: map[string]string{"regions": "us-east-1", "profile": "ops"}}, detect.StatusNotAllowed},
		"regions and all": {detect.Item{Form: "access_key", Settings: regions}, detect.StatusReady},
	} {
		_, s := surveyRole(t, awsMachine(nil, ""), func(o *detect.Options) {
			if err := o.Keyring.Set(ecs.ID, c.item); err != nil {
				t.Fatal(err)
			}
		})
		if s.Status != c.status {
			t.Errorf("%s: status %q (%s), want %q", name, s.Status, s.Why, c.status)
		}
		if c.status == detect.StatusNotAllowed && !strings.HasPrefix(s.Why, "the credential in the OS keychain cannot be used: ") {
			t.Errorf("%s: why %q", name, s.Why)
		}
	}
}

// Nothing is said of a key for a source that is left out, and every AWS source
// that is not says it.
func TestSurvey_AWSRolesOnlyLeftOut(t *testing.T) {
	m := awsMachine(map[string]string{"AWS_ACCESS_KEY_ID": exampleKey}, "")
	o := opts(t, registry(t, ecs.NewRolesOnly(), agentcore.NewRolesOnly()), m)
	p, err := detect.Survey(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{ecs.ID, agentcore.ID} {
		if s := find(t, p, id); s.Status != detect.StatusNotAllowed {
			t.Errorf("%s: status %q", id, s.Status)
		}
	}
	o.Skip = []string{ecs.ID}
	if p, err = detect.Survey(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if s := find(t, p, ecs.ID); s.Status != detect.StatusLeftOut || len(s.NotAllowed) != 0 || strings.Contains(s.Why, "AWS") {
		t.Errorf("left out: %q (%s), %v", s.Status, s.Why, s.NotAllowed)
	}
}

// A run says why in one line for all the sources with the same reason, and
// names what was given once.
func TestPlan_NotAllowed(t *testing.T) {
	refused := func(id, why string, given ...string) detect.Source {
		s := detect.Source{ID: id, Status: detect.StatusNotAllowed, NotAllowed: given}
		s.Info.Spec.Refuses.Why = why
		return s
	}
	p := detect.Plan{Sources: []detect.Source{
		refused("alpha", "a role only", "ALPHA_KEY", "KEY"),
		{ID: "beta", Status: detect.StatusReady},
		refused("gamma", "no file", "~/.gamma"),
		refused("delta", "a role only", "KEY"),
	}}
	want := []string{
		"alpha and delta are not connected: ALPHA_KEY and KEY cannot be used: a role only",
		"gamma is not connected: ~/.gamma cannot be used: no file",
	}
	if got := p.NotAllowed(); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	if got := (&detect.Plan{Sources: []detect.Source{{ID: "beta", Status: detect.StatusMissing}}}).NotAllowed(); got != nil {
		t.Errorf("%q with nothing refused", got)
	}
}

// With roles only, a person is offered the role and asked for the regions, and
// is told nothing of a key.
func TestPrepare_AWSRolesOnlyOffersTheRole(t *testing.T) {
	const head = "New: Amazon ECS detected. Connecting it adds agents.\n" +
		"Amazon ECS detected. It can read with the " + awsRole + ".\n"
	vars := map[string]string{taskRole: "/v2/x", "AWS_REGION": "us-east-1"}

	o := opts(t, registry(t, ecs.NewRolesOnly()), awsMachine(vars, ""))
	o.Keyring = detecttest.BrokenKeyring(t, errors.New("down"))
	term := detecttest.NewTerminal(t).Line("y").Line("")
	p := prep(t, o, term)
	want := head + "  Use it? [y/N]: y\n  regions [us-east-1]: \nThe OS keychain cannot be used here, so it is used for this run only. Set " + ecsRegions + " to keep it.\n"
	if got := term.Transcript(); got != want {
		t.Errorf("transcript:\n%s\nwant:\n%s", got, want)
	}
	if jobs := p.Jobs(); len(jobs) != 1 || jobs[0].Settings["regions"] != "us-east-1" || len(jobs[0].Credential) != 0 {
		t.Errorf("jobs: %+v", jobs)
	}

	o = opts(t, registry(t, ecs.NewRolesOnly()), awsMachine(vars, ""))
	term = detecttest.NewTerminal(t).Line("yes").Line("eu-west-1")
	p = prep(t, o, term)
	if want := head + "  Use it? [y/N]: yes\n  regions [us-east-1]: eu-west-1\nStored in the OS keychain.\n"; term.Transcript() != want {
		t.Errorf("transcript:\n%s\nwant:\n%s", term.Transcript(), want)
	}
	if jobs := p.Jobs(); len(jobs) != 1 || jobs[0].Settings["regions"] != "eu-west-1" {
		t.Errorf("jobs with a region typed: %+v", jobs)
	}
	again := detecttest.NewTerminal(t)
	if p = prep(t, o, again); again.Transcript() != "" || find(t, p, ecs.ID).Status != detect.StatusReady {
		t.Errorf("second run: %q, said %q", find(t, p, ecs.ID).Status, again.Transcript())
	}

	o = opts(t, registry(t, ecs.NewRolesOnly()), awsMachine(vars, ""))
	term = detecttest.NewTerminal(t).Line("")
	prep(t, o, term)
	if want := head + "  Use it? [y/N]: \nSkipped. To add it later: trustabl-discover connect cloud-ecs\n"; term.Transcript() != want {
		t.Errorf("transcript:\n%s\nwant:\n%s", term.Transcript(), want)
	}
}

// With roles only, a source that was given a key asks nothing.
func TestPrepare_AWSRolesOnlyAsksNothingWithAKey(t *testing.T) {
	o := opts(t, registry(t, ecs.NewRolesOnly()), awsMachine(map[string]string{taskRole: "/v2/x", "AWS_REGION": "us-east-1", "AWS_ACCESS_KEY_ID": exampleKey}, ""))
	term := detecttest.NewTerminal(t)
	p := prep(t, o, term)
	if want := "New: Amazon ECS detected. Connecting it adds agents.\n"; term.Transcript() != want {
		t.Errorf("transcript:\n%s", term.Transcript())
	}
	if s := find(t, p, ecs.ID); s.Status != detect.StatusNotAllowed || len(p.Jobs()) != 0 {
		t.Errorf("status %q, %d jobs", s.Status, len(p.Jobs()))
	}
}
