package cli

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/agentcore"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/connectors/ecs"
	"github.com/trustabl/shadow-ai/connectors/ecs/ecstest"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/report"
)

// The commands as the Docker image runs them: the sources that read AWS do it
// with an IAM role only.

const (
	awsRole          = "IAM role of this task, pod or instance"
	ecsRegions       = "TRUSTABL_CLOUD_ECS_REGIONS"
	agentcoreRegions = "TRUSTABL_BEDROCK_AGENTCORE_REGIONS"
	taskRole         = "AWS_CONTAINER_CREDENTIALS_FULL_URI"
)

// keyWord finds a name for an AWS key or a profile.
var keyWord = regexp.MustCompile(`(?i)access[ _-]?key|secret|session[ _-]?token|profile|\bkeys?\b|\.aws`)

// imageRegistry is every source as the image has it.
func imageRegistry(t *testing.T) *connector.Registry {
	t.Helper()
	reg, err := all.RolesOnlyRegistry()
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// container is a machine as the image makes it, with vars set.
func container(vars map[string]string) detecttest.Machine {
	return detecttest.Machine{GOOS: "linux", Home: "/state", Vars: vars, Files: map[string][]byte{}}
}

func TestAWSRolesOnly(t *testing.T) {
	asked := ""
	answers := func(err error) func(string) (fs.FileInfo, error) {
		return func(path string) (fs.FileInfo, error) {
			asked = path
			return nil, err
		}
	}
	missing := &fs.PathError{Op: "lstat", Path: rolesOnlyFile, Err: fs.ErrNotExist}
	for _, c := range []struct {
		name, goos string
		err        error
		want       bool
	}{
		{"the image", "linux", nil, true},
		{"any other Linux machine", "linux", missing, false},
		// Whatever keeps the file from being looked at does not turn it off.
		{"a file that cannot be looked at", "linux", fs.ErrPermission, true},
		{"Windows", "windows", nil, false},
		{"a Mac", "darwin", nil, false},
	} {
		asked = ""
		if got := awsRolesOnly(c.goos, answers(c.err)); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
		if (asked == rolesOnlyFile) != (c.goos == "linux") {
			t.Errorf("%s: looked at %q", c.name, asked)
		}
	}
}

// Outside the image, the sources take a key as they did.
func TestBuiltIn(t *testing.T) {
	for _, on := range []bool{false, true} {
		reg, err := builtIn(on)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{ecs.ID, agentcore.ID} {
			c, ok := reg.Get(id)
			if !ok {
				t.Fatalf("no source %s", id)
			}
			if takesKey := len(c.Info().Spec.Credentials) > 0; takesKey == on {
				t.Errorf("roles only %v: %s takes a key: %v", on, id, takesKey)
			}
		}
	}
}

func TestImage_ConnectAsksForNoKey(t *testing.T) {
	for id, regions := range map[string]string{ecs.ID: ecsRegions, agentcore.ID: agentcoreRegions} {
		for _, args := range [][]string{{"connect", id}, {"connect", id, "--form", "access_key"}} {
			d, term := connectDeps(t, imageRegistry(t))
			code, out, errOut := runDeps(d, args...)
			if code != 0 || errOut != "" {
				t.Fatalf("%v: exit %d: %s", args, code, errOut)
			}
			if want := id + " takes no credential. It reads with the " + awsRole + ": set " + regions + ".\n"; out != want {
				t.Errorf("%v: output %q, want %q", args, out, want)
			}
			if term.Transcript() != "" {
				t.Errorf("%v asked:\n%s", args, term.Transcript())
			}
		}
	}
}

func TestImage_SourcesNamesNoKey(t *testing.T) {
	list := func(reg *connector.Registry) string {
		code, out, errOut := runDeps(listOnlyDeps(t, reg), "sources")
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		return out
	}
	out := list(imageRegistry(t))
	if w := keyWord.FindString(out); w != "" {
		t.Errorf("sources says %q:\n%s", w, out)
	}
	usual, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	if out != list(usual) {
		t.Errorf("sources differs in the image:\n%s", out)
	}
}

// doctorRow is the cells of a source's row.
func doctorRow(t *testing.T, out, id string) []string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, id+" ") {
			return regexp.MustCompile(` {2,}`).Split(strings.TrimSpace(line), -1)
		}
	}
	t.Fatalf("doctor has no row for %s:\n%s", id, out)
	return nil
}

// Doctor names no key to a person who gave none, and sends nobody to connect.
func TestImage_DoctorNamesNoKey(t *testing.T) {
	for _, c := range []struct {
		name               string
		vars               map[string]string
		args               []string
		status, credential string
		says               string
	}{
		{name: "nothing set up", status: detect.StatusNotDetected, credential: "none"},
		{name: "a region", vars: map[string]string{ecsRegions: "us-east-1"}, status: detect.StatusReady, credential: awsRole},
		{name: "a role and no region", vars: map[string]string{taskRole: "http://169.254.170.23/v1/credentials"},
			status: detect.StatusMissing, credential: "none", says: "cloud-ecs: to use the " + awsRole + ", set " + ecsRegions + "\n"},
		{name: "a role and AWS's region", vars: map[string]string{taskRole: "http://169.254.170.23/v1/credentials", "AWS_REGION": "us-east-1"},
			status: detect.StatusMissing, credential: "none",
			says: "cloud-ecs: the " + awsRole + " is used once you set " + ecsRegions + ", name the source with --only, or say yes when a run asks\n"},
		{name: "a role and AWS's region, named", vars: map[string]string{taskRole: "http://169.254.170.23/v1/credentials", "AWS_REGION": "us-east-1"},
			args: []string{"--only", ecs.ID}, status: detect.StatusReady, credential: awsRole + " (borrowed)"},
	} {
		code, out, errOut := runDeps(testDeps(t, imageRegistry(t), container(c.vars)), append([]string{"doctor"}, c.args...)...)
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", c.name, code, errOut)
		}
		if row := doctorRow(t, out, ecs.ID); row[1] != c.status || row[2] != c.credential {
			t.Errorf("%s: row %q, want %q and %q", c.name, row, c.status, c.credential)
		}
		if !strings.Contains(out, c.says) {
			t.Errorf("%s: doctor does not say %q:\n%s", c.name, c.says, out)
		}
		if w := keyWord.FindString(out); w != "" {
			t.Errorf("%s: doctor says %q:\n%s", c.name, w, out)
		}
		for _, id := range []string{ecs.ID, agentcore.ID} {
			if strings.Contains(out, "connect "+id) {
				t.Errorf("%s: doctor sends a person to connect %s:\n%s", c.name, id, out)
			}
		}
	}
}

// Doctor names a key that was given, by its variable and never its value.
func TestImage_DoctorNamesAKeyThatWasGiven(t *testing.T) {
	m := container(map[string]string{ecsRegions: "us-east-1", taskRole: "http://169.254.170.23/v1/credentials",
		"AWS_ACCESS_KEY_ID": ecstest.SampleAccessKeyID, "AWS_SECRET_ACCESS_KEY": ecstest.SampleSecretAccessKey})
	code, out, errOut := runDeps(testDeps(t, imageRegistry(t), m), "doctor")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, id := range []string{ecs.ID, agentcore.ID} {
		if row := doctorRow(t, out, id); row[1] != detect.StatusNotAllowed || row[2] != "none" {
			t.Errorf("row %q", row)
		}
		if want := id + ": AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY cannot be used: this image reads AWS with an IAM role only\n"; strings.Count(out, want) != 1 {
			t.Errorf("doctor does not say once %q:\n%s", want, out)
		}
	}
	if strings.Contains(out+errOut, ecstest.SampleAccessKeyID) || strings.Contains(out+errOut, ecstest.SampleSecretAccessKey) {
		t.Error("doctor printed a value")
	}
}

// awsStandIn stands in, on this machine only, for the parts of AWS a run asks:
// the address that gives a task its role, STS and ECS. It counts what each was
// asked.
type awsStandIn struct {
	role, sts, ecs        atomic.Int32
	roleURL, stsURL, base string
}

func newAWS(t *testing.T) *awsStandIn {
	t.Helper()
	// The role is read from this process's own variables, as the AWS SDK does.
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(strings.ToUpper(name), "AWS_") {
			t.Setenv(name, "")
		}
	}
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	a := &awsStandIn{}
	serve := func(count *atomic.Int32, h http.HandlerFunc) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			h(w, r)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	a.roleURL = serve(&a.role, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"AccessKeyId":%q,"SecretAccessKey":%q,"Token":"role-token","Expiration":%q}`,
			ecstest.SampleAccessKeyID, ecstest.SampleSecretAccessKey, time.Now().UTC().Add(6*time.Hour).Format(time.RFC3339))
	}) + "/v2/credentials/task"
	a.stsURL = serve(&a.sts, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		fmt.Fprint(w, `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult><Arn>arn:aws:sts::123456789012:assumed-role/reader/task</Arn><UserId>AROAEXAMPLE:task</UserId><Account>123456789012</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
	})
	a.base = serve(&a.ecs, ecstest.Handler(ecstest.Sample()).ServeHTTP)
	return a
}

// run runs the command in the image, with the machine m, and returns its exit
// code, its output, its errors and the report folder.
func (a *awsStandIn) run(t *testing.T, m detecttest.Machine, args ...string) (code int, stdout, stderr, dir string) {
	t.Helper()
	d := testDeps(t, imageRegistry(t), m)
	client := connectortest.Options()
	d.client = &client
	d.endpoints = map[string]string{"sts": a.stsURL, "ecs": a.base, "agentcore": a.base}
	dir = filepath.Join(t.TempDir(), "r")
	code, stdout, stderr = runDeps(d, append([]string{"--no-endpoint", "--yes", "--out", dir}, args...)...)
	return code, stdout, stderr, dir
}

func (a *awsStandIn) asked() int32 { return a.role.Load() + a.sts.Load() + a.ecs.Load() }

func TestImage_RunReadsWithTheRole(t *testing.T) {
	a := newAWS(t)
	t.Setenv(taskRole, a.roleURL)
	code, stdout, stderr, dir := a.run(t, container(map[string]string{ecsRegions: ecstest.SampleRegion, taskRole: a.roleURL}))
	// The sample org has one task with no image digest, so the read is a
	// partial one.
	r := readJSONReport(t, dir)
	if status, _ := r.source(t, ecs.ID); status != connector.StatusPartial || len(r.Observations) != 2 {
		t.Fatalf("exit %d, status %q, %d observations\n%s%s", code, status, len(r.Observations), stdout, stderr)
	}
	if a.role.Load() == 0 || a.ecs.Load() == 0 {
		t.Errorf("the role was asked for %d times, and ECS %d times", a.role.Load(), a.ecs.Load())
	}
	if w := keyWord.FindString(stdout + stderr); w != "" || strings.Contains(stderr, "note:") {
		t.Errorf("the run says %q:\n%s%s", w, stdout, stderr)
	}
}

func TestImage_RunWithNoRole(t *testing.T) {
	a := newAWS(t)
	_, stdout, stderr, dir := a.run(t, container(map[string]string{ecsRegions: ecstest.SampleRegion}))
	if status, _ := readJSONReport(t, dir).source(t, ecs.ID); status != connector.StatusNotConnected {
		t.Errorf("status %q", status)
	}
	if want := "note: cloud-ecs is not connected: no IAM role was found: give this task, pod or instance a role\n"; !strings.Contains(stderr, want) {
		t.Errorf("stderr %q, want %q", stderr, want)
	}
	if w := keyWord.FindString(stdout + stderr); w != "" || a.asked() != 0 {
		t.Errorf("the run says %q, and asked AWS %d times:\n%s%s", w, a.asked(), stdout, stderr)
	}
}

// A run that is given a key says so once, names what was given and never its
// value, and asks AWS for nothing: the role that is there does not stand in for
// the key.
func TestImage_RunUsesNoKey(t *testing.T) {
	const id, secret = ecstest.SampleAccessKeyID, ecstest.SampleSecretAccessKey
	const both = "note: bedrock-agentcore and cloud-ecs are not connected: "
	const why = " cannot be used: this image reads AWS with an IAM role only\n"
	for _, c := range []struct {
		name string
		vars map[string]string
		file string
		note string
	}{
		{name: "the sources' own", vars: map[string]string{
			"TRUSTABL_CLOUD_ECS_ACCESS_KEY_ID": id, "TRUSTABL_CLOUD_ECS_SECRET_ACCESS_KEY": secret, "TRUSTABL_BEDROCK_AGENTCORE_SESSION_TOKEN": secret},
			note: both + "TRUSTABL_BEDROCK_AGENTCORE_SESSION_TOKEN, TRUSTABL_CLOUD_ECS_ACCESS_KEY_ID and TRUSTABL_CLOUD_ECS_SECRET_ACCESS_KEY" + why},
		{name: "one source's own", vars: map[string]string{"TRUSTABL_CLOUD_ECS_ACCESS_KEY_ID": id},
			note: "note: cloud-ecs is not connected: TRUSTABL_CLOUD_ECS_ACCESS_KEY_ID" + why},
		{name: "AWS's", vars: map[string]string{"AWS_ACCESS_KEY_ID": id, "AWS_SECRET_ACCESS_KEY": secret, "AWS_SESSION_TOKEN": secret},
			note: both + "AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY and AWS_SESSION_TOKEN" + why},
		{name: "a file", file: "/state/.aws/credentials", note: both + "~/.aws/credentials" + why},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newAWS(t)
			t.Setenv(taskRole, a.roleURL)
			m := container(map[string]string{ecsRegions: ecstest.SampleRegion, agentcoreRegions: "us-east-1", taskRole: a.roleURL})
			for k, v := range c.vars {
				m.Vars[k] = v
				t.Setenv(k, v)
			}
			if c.file != "" {
				m.Files[filepath.FromSlash(c.file)] = []byte("[default]\naws_access_key_id = " + id + "\naws_secret_access_key = " + secret + "\n")
			}
			args := []string{"--only", ecs.ID}
			if strings.HasPrefix(c.note, both) {
				args = []string{"--only", ecs.ID + "," + agentcore.ID}
			}
			_, stdout, stderr, dir := a.run(t, m, args...)

			var notes []string
			for _, line := range strings.SplitAfter(stderr, "\n") {
				if strings.HasPrefix(line, "note: ") {
					notes = append(notes, line)
				}
			}
			if !slices.Equal(notes, []string{c.note}) {
				t.Errorf("notes %q, want %q", notes, c.note)
			}
			if a.asked() != 0 {
				t.Errorf("AWS was asked %d times", a.asked())
			}
			if status, _ := readJSONReport(t, dir).source(t, ecs.ID); status != connector.StatusNotConnected {
				t.Errorf("status %q", status)
			}
			said := stdout + stderr
			for _, name := range []string{report.FileJSON, report.FileSARIF, report.FileHTML} {
				data, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				said += string(data)
			}
			if strings.Contains(said, id) || strings.Contains(said, secret) {
				t.Error("the run wrote or printed a value")
			}
		})
	}
}

// A run that leaves the AWS sources out says nothing of a key.
func TestImage_LeftOutSaysNothing(t *testing.T) {
	a := newAWS(t)
	m := container(map[string]string{"AWS_ACCESS_KEY_ID": ecstest.SampleAccessKeyID})
	_, stdout, stderr, _ := a.run(t, m, "--skip", ecs.ID+","+agentcore.ID)
	if strings.Contains(stdout+stderr, "AWS") {
		t.Errorf("the run says:\n%s%s", stdout, stderr)
	}
}

// The HTML report says how each AWS source is set up in the image, where
// connect stores nothing.
func TestImage_PageSaysHowToSetUp(t *testing.T) {
	setup := func(reg *connector.Registry, id string, vars map[string]string) any {
		dir := filepath.Join(t.TempDir(), "r")
		if code, _, errOut := runDeps(testDeps(t, reg, container(vars)), "--no-endpoint", "--yes", "--out", dir); code != 5 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		sources, _ := pageData(t, dir)["sources"].(map[string]any)
		src, ok := sources[id].(map[string]any)
		if !ok {
			t.Fatalf("the page has no source %s: %v", id, sources)
		}
		return src["setup"]
	}
	for id, regions := range map[string]string{ecs.ID: ecsRegions, agentcore.ID: agentcoreRegions} {
		if got, want := setup(imageRegistry(t), id, nil), "It reads with the "+awsRole+": set "+regions+"."; got != want {
			t.Errorf("%s: setup %q, want %q", id, got, want)
		}
		// With a key given, the regions are not what is wrong.
		given := map[string]string{regions: "us-east-1", "AWS_ACCESS_KEY_ID": ecstest.SampleAccessKeyID}
		if got, want := setup(imageRegistry(t), id, given), "AWS_ACCESS_KEY_ID cannot be used: this image reads AWS with an IAM role only."; got != want {
			t.Errorf("%s with a key: setup %q, want %q", id, got, want)
		}
	}
	usual, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	if got := setup(usual, ecs.ID, nil); got != nil {
		t.Errorf("outside the image: setup %q", got)
	}
	if got := setup(imageRegistry(t), "okta", nil); got != nil {
		t.Errorf("okta: setup %q", got)
	}
}
