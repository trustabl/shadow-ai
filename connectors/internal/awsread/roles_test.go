package awsread_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/awsread"
	"github.com/trustabl/shadow-ai/connectors/internal/awsread/awsreadtest"
)

const (
	roleKey    = "ASIAOFTHEROLE0000001"
	roleSecret = "secret-of-the-role-1"
	targetRole = "arn:aws:iam::111122223333:role/reader"
)

// taskRole offers what ECS gives a task, with a stand-in for its address.
func taskRole(t *testing.T) {
	t.Helper()
	u, err := url.Parse(awsreadtest.NewRoleEndpoint(t, roleKey, roleSecret))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(awsread.SetTaskRoleHost("http://" + u.Host))
	t.Setenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", u.Path)
}

// offeredRoles are the ways AWS gives a role to what runs there. offer sets
// one up and returns the key id of the credentials it hands out.
var offeredRoles = []struct {
	name  string
	offer func(t *testing.T, sts *awsreadtest.STS) string
	// fixed is set where the SDK's own chain asks an address that no test can
	// stand in for.
	fixed bool
}{
	{name: "ECS task", fixed: true, offer: func(t *testing.T, _ *awsreadtest.STS) string {
		taskRole(t)
		return roleKey
	}},
	{name: "EKS Pod Identity", offer: func(t *testing.T, _ *awsreadtest.STS) string {
		address, token := awsreadtest.NewPodIdentity(t, roleKey, roleSecret)
		t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", address)
		t.Setenv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", token)
		return roleKey
	}},
	{name: "EKS web identity", offer: func(t *testing.T, sts *awsreadtest.STS) string {
		webIdentity(t, sts.URL)
		return sts.RoleKeyID
	}},
	{name: "EC2 instance", offer: func(t *testing.T, _ *awsreadtest.STS) string {
		t.Setenv("AWS_EC2_METADATA_DISABLED", "")
		t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", awsreadtest.NewInstance(t, roleKey, roleSecret))
		return roleKey
	}},
}

func modeName(rolesOnly bool) string {
	if rolesOnly {
		return "roles only"
	}
	return "default chain"
}

// Every role reads in both modes, by itself and with another role on top.
func TestCredentials_EveryRole(t *testing.T) {
	for _, r := range offeredRoles {
		for _, rolesOnly := range []bool{false, true} {
			if r.fixed && !rolesOnly {
				continue
			}
			t.Run(r.name+"/"+modeName(rolesOnly), func(t *testing.T) {
				awsreadtest.Isolate(t)
				sts := awsreadtest.NewSTS(t)
				key := r.offer(t, sts)
				auth := awsread.Auth{Region: "us-east-1", RolesOnly: rolesOnly, STSEndpoint: sts.URL}

				creds, err := awsread.Credentials(context.Background(), auth)
				if err != nil {
					t.Fatalf("the role alone: %v", err)
				}
				if got, err := creds.Retrieve(context.Background()); err != nil || got.AccessKeyID != key {
					t.Errorf("the role alone signs as %q, %v; want %q", got.AccessKeyID, err, key)
				}
				if n := sts.CallerIdentityCalls(); n != 1 {
					t.Errorf("GetCallerIdentity calls = %d, want 1", n)
				}

				auth.RoleARN, auth.ExternalID = targetRole, "ext-7"
				creds, err = awsread.Credentials(context.Background(), auth)
				if err != nil {
					t.Fatalf("a role on top: %v", err)
				}
				if got, err := creds.Retrieve(context.Background()); err != nil || got.AccessKeyID != sts.RoleKeyID || got.SessionToken != sts.RoleToken {
					t.Errorf("a role on top signs as %q, %v", got.AccessKeyID, err)
				}
				want := awsreadtest.AssumeCall{RoleARN: targetRole, SessionName: "trustabl-discover", ExternalID: "ext-7", AccessKeyID: key}
				if calls := sts.AssumeCalls(); len(calls) != 1 || calls[0] != want {
					t.Errorf("AssumeRole calls = %+v, want one %+v", calls, want)
				}
			})
		}
	}
}

// keyFile is a shared file that holds the test's key, under a profile's header.
func keyFile(header string) string {
	return fmt.Sprintf("[%s]\naws_access_key_id = %s\naws_secret_access_key = %s\n", header, envKey, envSecret)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// homeFiles puts the SDK's two shared files in a home folder of the test's.
func homeFiles(t *testing.T) (credentials, cfg string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), ".aws")
	oldCredentials, oldConfig := config.DefaultSharedCredentialsFiles, config.DefaultSharedConfigFiles
	t.Cleanup(func() {
		config.DefaultSharedCredentialsFiles, config.DefaultSharedConfigFiles = oldCredentials, oldConfig
	})
	credentials, cfg = filepath.Join(dir, "credentials"), filepath.Join(dir, "config")
	config.DefaultSharedCredentialsFiles, config.DefaultSharedConfigFiles = []string{credentials}, []string{cfg}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "")
	t.Setenv("AWS_CONFIG_FILE", "")
	return credentials, cfg
}

// Every key the SDK takes signs with the default chain, and none signs with
// roles only: not by itself, and not when a role is there too.
func TestCredentials_EveryKey(t *testing.T) {
	setKey := func(id, secret string) func(*testing.T, awsreadtest.Paths) {
		return func(t *testing.T, _ awsreadtest.Paths) {
			t.Setenv(id, envKey)
			t.Setenv(secret, envSecret)
		}
	}
	for _, k := range []struct {
		name string
		give func(t *testing.T, p awsreadtest.Paths)
		// inFile is set for a key in a file nothing names: the file is not
		// opened, so a role that is there reads. Detection reports the file.
		inFile bool
	}{
		{name: "AWS_ACCESS_KEY_ID", give: setKey("AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY")},
		{name: "AWS_ACCESS_KEY", give: setKey("AWS_ACCESS_KEY", "AWS_SECRET_KEY")},
		{name: "AWS_SESSION_TOKEN", give: func(t *testing.T, p awsreadtest.Paths) {
			setKey("AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY")(t, p)
			t.Setenv("AWS_SESSION_TOKEN", "a-session-token")
		}},
		{name: "AWS_PROFILE", give: func(t *testing.T, p awsreadtest.Paths) {
			writeFile(t, p.Credentials, keyFile("work"))
			t.Setenv("AWS_PROFILE", "work")
		}},
		{name: "AWS_DEFAULT_PROFILE", give: func(t *testing.T, p awsreadtest.Paths) {
			writeFile(t, p.Credentials, keyFile("work"))
			t.Setenv("AWS_DEFAULT_PROFILE", "work")
		}},
		{name: "AWS_SHARED_CREDENTIALS_FILE", inFile: true, give: func(t *testing.T, p awsreadtest.Paths) {
			writeFile(t, p.Credentials, keyFile("default"))
		}},
		{name: "AWS_CONFIG_FILE", inFile: true, give: func(t *testing.T, p awsreadtest.Paths) {
			writeFile(t, p.Config, keyFile("default"))
		}},
		{name: "credentials in the home folder", inFile: true, give: func(t *testing.T, _ awsreadtest.Paths) {
			credentials, _ := homeFiles(t)
			writeFile(t, credentials, keyFile("default"))
		}},
		{name: "config in the home folder", inFile: true, give: func(t *testing.T, _ awsreadtest.Paths) {
			_, cfg := homeFiles(t)
			writeFile(t, cfg, keyFile("default"))
		}},
	} {
		setup := func(t *testing.T) (*awsreadtest.STS, awsread.Auth) {
			paths := awsreadtest.Isolate(t)
			sts := awsreadtest.NewSTS(t)
			k.give(t, paths)
			return sts, awsread.Auth{Region: "us-east-1", RoleARN: targetRole, STSEndpoint: sts.URL}
		}
		t.Run(k.name+"/default chain", func(t *testing.T) {
			sts, auth := setup(t)
			if _, err := awsread.Credentials(context.Background(), auth); err != nil {
				t.Fatal(err)
			}
			if calls := sts.AssumeCalls(); len(calls) != 1 || calls[0].AccessKeyID != envKey {
				t.Errorf("the key did not sign: %+v", calls)
			}
		})
		t.Run(k.name+"/roles only", func(t *testing.T) {
			sts, auth := setup(t)
			auth.RolesOnly = true
			_, err := awsread.Credentials(context.Background(), auth)
			wantCode(t, err, connector.CodeNotConnected)
			if calls := sts.AssumeCalls(); len(calls) != 0 {
				t.Errorf("something signed: %+v", calls)
			}
		})
		t.Run(k.name+"/roles only and a role", func(t *testing.T) {
			sts, auth := setup(t)
			auth.RolesOnly = true
			taskRole(t)
			_, err := awsread.Credentials(context.Background(), auth)
			calls := sts.AssumeCalls()
			if k.inFile {
				if err != nil || len(calls) != 1 || calls[0].AccessKeyID != roleKey {
					t.Errorf("the role did not sign: %+v, %v", calls, err)
				}
				return
			}
			wantCode(t, err, connector.CodeNotConnected)
			if len(calls) != 0 {
				t.Errorf("the role stood in for a key that was given: %+v", calls)
			}
		})
	}
}

// A profile that signs in, or that runs a command for its credentials, is in a
// file, and no file is opened.
func TestCredentials_RolesOnlyOpensNoFile(t *testing.T) {
	for name, body := range map[string]string{
		"sso":                "[default]\nsso_session = acme\nsso_account_id = 111122223333\nsso_role_name = reader\n\n[sso-session acme]\nsso_region = us-east-1\nsso_start_url = https://acme.awsapps.test/start\n",
		"credential_process": "[default]\ncredential_process = /nonexistent/tool\n",
		"not a config file":  "[default\n= =\n",
	} {
		t.Run(name, func(t *testing.T) {
			paths := awsreadtest.Isolate(t)
			writeFile(t, paths.Config, body)
			sts := awsreadtest.NewSTS(t)
			taskRole(t)
			creds, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", RolesOnly: true, STSEndpoint: sts.URL})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := creds.Retrieve(context.Background()); err != nil || got.AccessKeyID != roleKey {
				t.Errorf("Retrieve = %q, %v; want the role's", got.AccessKeyID, err)
			}
		})
	}
}

// keyWords are the words that no text of a connector may hold when it reads
// with a role only and no key was given.
var keyWords = regexp.MustCompile(`(?i)key|profile|session_token|secret|credential chain`)

// With roles only, a problem says what to do about the role. It holds no word
// about a key or a profile, and no value.
func TestCredentials_RolesOnlyProblems(t *testing.T) {
	const gone = "http://127.0.0.1:1"
	for _, c := range []struct {
		name, code, says string
		set              func(t *testing.T, sts *awsreadtest.STS, a *awsread.Auth)
	}{
		{"no role", connector.CodeNotConnected, "give this task, pod or instance a role", func(*testing.T, *awsreadtest.STS, *awsread.Auth) {}},
		{"a task role that is gone", connector.CodeNotConnected, "no IAM role was found", func(t *testing.T, _ *awsreadtest.STS, _ *awsread.Auth) {
			t.Cleanup(awsread.SetTaskRoleHost(gone))
			t.Setenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "/role-path")
		}},
		{"a pod role that is gone", connector.CodeNotConnected, "no IAM role was found", func(t *testing.T, _ *awsreadtest.STS, _ *awsread.Auth) {
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", gone+"/role-path")
		}},
		{"a pod role with no token", connector.CodeNotConnected, "no IAM role was found", func(t *testing.T, _ *awsreadtest.STS, _ *awsread.Auth) {
			address, token := awsreadtest.NewPodIdentity(t, roleKey, roleSecret)
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", address)
			t.Setenv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", token+"-missing")
		}},
		{"an address that gives no role", connector.CodeNotConnected, "AWS_CONTAINER_CREDENTIALS_FULL_URI does not name", func(t *testing.T, _ *awsreadtest.STS, _ *awsread.Auth) {
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", "https://169.254.1.1/role-path")
		}},
		{"an instance address that gives no role", connector.CodeNotConnected, "AWS_EC2_METADATA_SERVICE_ENDPOINT does not name", func(t *testing.T, _ *awsreadtest.STS, _ *awsread.Auth) {
			t.Setenv("AWS_EC2_METADATA_DISABLED", "")
			t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", "http://169.254.1.1/")
		}},
		{"a path that is not one", connector.CodeNotConnected, "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI does not name", func(t *testing.T, _ *awsreadtest.STS, _ *awsread.Auth) {
			t.Setenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "@corp.test/role-path")
		}},
		{"a web identity with no role", connector.CodeNotConnected, "AWS_ROLE_ARN", func(t *testing.T, sts *awsreadtest.STS, _ *awsread.Auth) {
			webIdentity(t, sts.URL)
			t.Setenv("AWS_ROLE_ARN", "")
		}},
		{"a web identity with no token", connector.CodeNotConnected, "no IAM role was found", func(t *testing.T, sts *awsreadtest.STS, _ *awsread.Auth) {
			webIdentity(t, sts.URL)
			t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", filepath.Join(t.TempDir(), "missing"))
		}},
		{"a web identity AWS refuses", connector.CodeNotConnected, "did not accept", func(t *testing.T, sts *awsreadtest.STS, _ *awsread.Auth) {
			webIdentity(t, sts.URL)
			sts.Refuse(http.StatusForbidden)
		}},
		{"a web identity and no network", connector.CodeUnreachable, "could not be reached", func(t *testing.T, _ *awsreadtest.STS, a *awsread.Auth) {
			webIdentity(t, gone)
			a.STSEndpoint = gone
		}},
		{"a role AWS refuses", connector.CodeNotConnected, "did not accept", func(t *testing.T, sts *awsreadtest.STS, _ *awsread.Auth) {
			taskRole(t)
			sts.Refuse(http.StatusForbidden)
		}},
		{"a role that may not assume the other", connector.CodeCredentialRefused, "assume the role", func(t *testing.T, sts *awsreadtest.STS, a *awsread.Auth) {
			taskRole(t)
			a.RoleARN = targetRole
			sts.Refuse(http.StatusForbidden)
		}},
		{"settings the SDK does not take", connector.CodeNotConnected, "could not be loaded", func(t *testing.T, _ *awsreadtest.STS, _ *awsread.Auth) {
			taskRole(t)
			t.Setenv("AWS_MAX_ATTEMPTS", "many")
		}},
		{"a certificate file that is not there", connector.CodeNotConnected, "could not be loaded", func(t *testing.T, _ *awsreadtest.STS, _ *awsread.Auth) {
			taskRole(t)
			t.Setenv("AWS_CA_BUNDLE", filepath.Join(t.TempDir(), "missing.pem"))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			awsreadtest.Isolate(t)
			sts := awsreadtest.NewSTS(t)
			auth := awsread.Auth{Region: "us-east-1", RolesOnly: true, STSEndpoint: sts.URL}
			c.set(t, sts, &auth)
			_, err := awsread.Credentials(context.Background(), auth)
			wantCode(t, err, c.code)
			if !strings.Contains(err.Error(), c.says) {
				t.Errorf("the problem does not say %q: %v", c.says, err)
			}
			if w := keyWords.FindString(err.Error()); w != "" {
				t.Errorf("the problem says %q: %v", w, err)
			}
			for _, v := range []string{"127.0.0.1", "169.254", "corp.test", "arn:", "111122223333", "pod-token-value", "role-path", "missing"} {
				if strings.Contains(err.Error(), v) {
					t.Errorf("the problem holds %q: %v", v, err)
				}
			}
		})
	}
}

// With roles only, the first role offered is the one. When it fails, no other
// role stands in for it.
func TestCredentials_RolesOnlyKeepsToTheFirstRole(t *testing.T) {
	var asked atomic.Int32
	other := func(t *testing.T) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			asked.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	for _, c := range []struct {
		name string
		set  func(t *testing.T, sts *awsreadtest.STS)
	}{
		{"a web identity before a task role", func(t *testing.T, sts *awsreadtest.STS) {
			webIdentity(t, sts.URL)
			sts.Refuse(http.StatusForbidden)
			t.Cleanup(awsread.SetTaskRoleHost(other(t)))
			t.Setenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "/role")
		}},
		{"a task role before another address", func(t *testing.T, _ *awsreadtest.STS) {
			t.Cleanup(awsread.SetTaskRoleHost("http://127.0.0.1:1"))
			t.Setenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "/role")
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", other(t)+"/role")
		}},
		{"a pod role before the instance", func(t *testing.T, _ *awsreadtest.STS) {
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", "http://127.0.0.1:1/role")
			t.Setenv("AWS_EC2_METADATA_DISABLED", "")
			t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", other(t))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			awsreadtest.Isolate(t)
			asked.Store(0)
			sts := awsreadtest.NewSTS(t)
			c.set(t, sts)
			_, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", RolesOnly: true, STSEndpoint: sts.URL})
			wantCode(t, err, connector.CodeNotConnected)
			if n := asked.Load(); n != 0 {
				t.Errorf("the other role was asked for %d times", n)
			}
		})
	}
}

// With roles only, an address that takes the connection and never answers is
// given up on in seconds, and AWS_EC2_METADATA_DISABLED is honoured.
func TestCredentials_RolesOnlySilentAddress(t *testing.T) {
	awsreadtest.Isolate(t)
	defer awsread.SetRoleTimeout(200 * time.Millisecond)()
	var asked atomic.Int32
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(stop)
	auth := awsread.Auth{Region: "us-east-1", RolesOnly: true, STSEndpoint: srv.URL}

	t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", srv.URL)
	_, err := awsread.Credentials(context.Background(), auth)
	wantCode(t, err, connector.CodeNotConnected)
	if n := asked.Load(); n != 0 {
		t.Errorf("the instance was asked %d times with its metadata off", n)
	}

	// The instance first: it is asked only when no address is named.
	for _, v := range [][2]string{{"AWS_EC2_METADATA_DISABLED", ""}, {"AWS_CONTAINER_CREDENTIALS_FULL_URI", srv.URL}} {
		t.Setenv(v[0], v[1])
		asked.Store(0)
		start := time.Now()
		_, err := awsread.Credentials(context.Background(), auth)
		wantCode(t, err, connector.CodeNotConnected)
		if took := time.Since(start); asked.Load() == 0 || took > 20*time.Second {
			t.Errorf("%s: asked %d times in %s", v[0], asked.Load(), took)
		}
	}
}

// A role comes from this machine, or from where ECS, EKS and EC2 give one.
func TestGivesRoles(t *testing.T) {
	const task, instance, both, none = "a task or a pod", "an instance", "both", "none"
	for address, want := range map[string]string{
		"http://169.254.170.2/v2/credentials/x": task,
		"http://169.254.170.23/v1/credentials":  task,
		"http://[fd00:ec2::23]/v1/credentials":  task,
		"http://169.254.169.254/":               instance,
		"http://169.254.169.254":                instance,
		"http://[fd00:ec2::254]":                instance,
		"http://127.0.0.1:9911/":                both,
		"https://127.0.0.2/":                    both,
		"http://[::1]:80/":                      both,
		"http://localhost:51679/x":              both,
		"http://169.254.170.2.corp.test/":       none,
		"http://169.254.169.254.corp.test/":     none,
		"http://169.254.170.2@corp.test/":       none,
		"http://169.254.169.254@corp.test/":     none,
		"http://localhost.corp.test/":           none,
		"https://corp.test/role":                none,
		"http://10.0.0.1/":                      none,
		"file:///etc/role":                      none,
		"169.254.170.2/v2":                      none,
		"http://":                               none,
		"http://[::1":                           none,
		"":                                      none,
	} {
		if got := awsread.TaskOrPodGivesRoles(address); got != (want == task || want == both) {
			t.Errorf("%q for a task or a pod: %v, want %s", address, got, want)
		}
		if got := awsread.InstanceGivesRoles(address); got != (want == instance || want == both) {
			t.Errorf("%q for an instance: %v, want %s", address, got, want)
		}
	}
}

// With roles only, a blank variable gives no key, so the role is used.
func TestCredentials_RolesOnlyBlankKey(t *testing.T) {
	awsreadtest.Isolate(t)
	sts := awsreadtest.NewSTS(t)
	taskRole(t)
	t.Setenv("AWS_ACCESS_KEY_ID", " ")
	t.Setenv("AWS_SECRET_ACCESS_KEY", " ")
	creds, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", RolesOnly: true, STSEndpoint: sts.URL})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := creds.Retrieve(context.Background()); err != nil || got.AccessKeyID != roleKey {
		t.Errorf("signs as %q, %v; want the role", got.AccessKeyID, err)
	}
}

// With roles only, an input or an Auth that holds a key or a profile is
// refused, whole or half, and the refusal names no field.
func TestRolesOnly_RefusesAGivenKey(t *testing.T) {
	awsreadtest.Isolate(t)
	taskRole(t)
	sts := awsreadtest.NewSTS(t)
	settings := map[string]string{awsread.SettingRegions: "us-west-2, eu-west-1", awsread.SettingRoleARN: targetRole, awsread.SettingExternalID: "ext-7"}
	in := connectortest.Input(settings, nil)
	in.Endpoints = map[string]string{"sts": sts.URL}
	auth, err := awsread.RoleAuthFrom(in)
	want := awsread.Auth{Region: "us-west-2", RoleARN: targetRole, ExternalID: "ext-7", RolesOnly: true, STSEndpoint: sts.URL}
	if err != nil || auth != want {
		t.Fatalf("RoleAuthFrom = %+v, %v; want %+v", auth, err, want)
	}
	for name, given := range map[string]awsread.Auth{
		awsread.FieldAccessKeyID:     {AccessKeyID: envKey},
		awsread.FieldSecretAccessKey: {SecretAccessKey: envSecret},
		awsread.FieldSessionToken:    {SessionToken: "tok"},
		awsread.SettingProfile:       {Profile: "ops"},
	} {
		in := connectortest.Input(map[string]string{awsread.SettingRegions: "us-west-2", awsread.SettingProfile: given.Profile}, map[string]string{
			awsread.FieldAccessKeyID: given.AccessKeyID, awsread.FieldSecretAccessKey: given.SecretAccessKey, awsread.FieldSessionToken: given.SessionToken})
		_, fromInput := awsread.RoleAuthFrom(in)
		given.Region, given.RolesOnly, given.STSEndpoint = "us-west-2", true, sts.URL
		_, fromAuth := awsread.Credentials(context.Background(), given)
		for _, err := range []error{fromInput, fromAuth} {
			wantCode(t, err, connector.CodeNotConnected)
			if !strings.Contains(err.Error(), "with an IAM role only") || strings.Contains(err.Error(), "_") {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
	if sts.CallerIdentityCalls() != 0 || len(sts.AssumeCalls()) != 0 {
		t.Error("the role stood in for what was given")
	}
}

// fullInfo is an Info that uses all of what an AWS connector takes.
func fullInfo() connector.Info {
	return connector.Info{ID: "x-aws", Name: "X", Roles: []connector.Role{connector.RoleFound}, Category: connector.CategoryCloud,
		Mode: connector.ModeSnapshot, Probes: awsread.Probes(), Spec: connector.Spec{
			Settings:    append(awsread.Settings(), connector.Field{Name: "registries", List: true}),
			Credentials: awsread.CredentialForms(),
			Ambient:     awsread.Ambient,
		}}
}

func fieldNames(spec connector.Spec) []string {
	var names []string
	for _, f := range spec.Settings {
		names = append(names, f.Name)
	}
	for _, form := range spec.Credentials {
		for _, f := range form.Fields {
			names = append(names, f.Name)
		}
	}
	return names
}

// An Info for roles only takes no key and no profile, and refuses each field
// it no longer takes.
func TestRolesOnly_Info(t *testing.T) {
	full := fullInfo()
	info := awsread.RolesOnly(full)
	if err := connector.CheckInfo(info); err != nil {
		t.Fatalf("CheckInfo: %v", err)
	}
	taken := fieldNames(info.Spec)
	if want := []string{awsread.SettingRegions, awsread.SettingRoleARN, awsread.SettingExternalID, "registries"}; !slices.Equal(taken, want) {
		t.Errorf("it takes %v, want %v", taken, want)
	}
	if info.Spec.Ambient != awsread.AmbientRole {
		t.Errorf("Ambient = %q", info.Spec.Ambient)
	}
	if !slices.Equal(info.Probes, awsread.RoleProbes()) {
		t.Errorf("probes = %v", info.Probes)
	}
	all := fieldNames(full.Spec)
	for _, name := range all {
		if slices.Contains(taken, name) == slices.Contains(info.Spec.Refuses.Fields, name) {
			t.Errorf("%s is neither taken nor refused, or both", name)
		}
	}
	if !slices.Contains(all, awsread.SettingProfile) {
		t.Error("the Info it was made from changed")
	}
	if len(full.Spec.Refuses.Fields)+len(full.Spec.Refuses.Signs) != 0 {
		t.Error("the default mode refuses something")
	}
}

// With roles only, detection knows a role by its variable's name and a region
// by its variable. It takes no key, and opens no file.
func TestDetectRole(t *testing.T) {
	detectRole := func(vars map[string]string) connector.Availability {
		env := connectortest.FakeEnv{Home: "/home/dana", Vars: vars}.Env()
		env.Files = func(path string) ([]byte, error) {
			t.Errorf("%s was opened", path)
			return nil, os.ErrNotExist
		}
		return awsread.DetectRole(env)
	}
	const value = "/v2/credentials/do-not-show"
	for _, name := range []string{"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_WEB_IDENTITY_TOKEN_FILE"} {
		av := detectRole(map[string]string{name: value, "AWS_DEFAULT_REGION": "us-east-2"})
		if !av.Detected || len(av.Signals) != 1 || av.Signals[0].Name != name || av.Settings[awsread.SettingRegions] != "us-east-2" {
			t.Errorf("%s: %+v", name, av)
		}
		if strings.Contains(fmt.Sprintf("%+v", av), value) {
			t.Errorf("%s: its value was kept", name)
		}
	}
	av := detectRole(map[string]string{"AWS_REGION": "eu-central-1", "AWS_DEFAULT_REGION": "us-east-2",
		"AWS_ACCESS_KEY_ID": envKey, "AWS_SECRET_ACCESS_KEY": envSecret, "AWS_SESSION_TOKEN": "tok", "AWS_PROFILE": "ops", "AWS_CONFIG_FILE": "/etc/aws"})
	if av.Detected || av.Credential != nil || av.From != "" || len(av.Settings) != 1 || av.Settings[awsread.SettingRegions] != "eu-central-1" {
		t.Errorf("a key: %+v", av)
	}
	if av := detectRole(map[string]string{"AWS_REGION": "nowhere"}); av.Detected || len(av.Settings) != 0 {
		t.Errorf("a region that is not one: %+v", av)
	}
}
