package detect

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
)

func oktaSpec() connector.Spec {
	return connector.Spec{
		Settings: []connector.Field{{Name: "domain", Required: true}, {Name: "client_id"}},
		Credentials: []connector.CredentialForm{
			{Name: "token", Fields: []connector.Field{{Name: "token", Required: true}}},
			{Name: "private_key", Fields: []connector.Field{{Name: "key_id", Required: true}, {Name: "private_key", Required: true}}},
		},
		FormSettings:    map[string][]string{"private_key": {"client_id"}},
		AddressSettings: []string{"domain"},
	}
}

func oktaInfo() connector.Info {
	return connector.Info{ID: "okta", Name: "Okta", Spec: oktaSpec()}
}

func vars(kv ...string) func(string) (string, bool) {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func hasNote(r resolved, sub string) bool {
	for _, n := range r.notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func TestResolve_Variables(t *testing.T) {
	p := planted()
	r := resolve(oktaInfo(), vars("TRUSTABL_OKTA_DOMAIN", "acme.okta.com", "TRUSTABL_OKTA_TOKEN", p), nil, nil, connector.Availability{})
	if r.status != StatusReady || r.origin != OriginEnv || r.form != "token" || r.from != "TRUSTABL_OKTA_TOKEN" {
		t.Fatalf("got %+v", r.status)
	}
	if r.credential["token"] != p || r.settings["domain"] != "acme.okta.com" {
		t.Error("values not carried")
	}
}

func TestResolve_VariablesFromNamesFollowFormOrder(t *testing.T) {
	r := resolve(oktaInfo(), vars("TRUSTABL_OKTA_DOMAIN", "acme.okta.com", "TRUSTABL_OKTA_PRIVATE_KEY", "k", "TRUSTABL_OKTA_KEY_ID", "i", "TRUSTABL_OKTA_CLIENT_ID", "c"), nil, nil, connector.Availability{})
	if r.status != StatusReady || r.form != "private_key" || r.from != "TRUSTABL_OKTA_KEY_ID, TRUSTABL_OKTA_PRIVATE_KEY" {
		t.Fatalf("status %q form %q from %q why %q", r.status, r.form, r.from, r.why)
	}
}

func TestResolve_KeychainBeforeFound(t *testing.T) {
	item := &Item{Form: "token", Settings: map[string]string{"domain": "acme.okta.com"}, Credential: Secret{"token": "stored"}}
	found := connector.Availability{Detected: true, Credential: map[string]string{"token": "found"}, From: "okta-cli", Settings: map[string]string{"domain": "acme.okta.com"}}
	r := resolve(oktaInfo(), vars(), item, nil, found)
	if r.status != StatusReady || r.origin != OriginKeychain || r.from != "OS keychain" || r.credential["token"] != "stored" {
		t.Fatalf("got status %q origin %q", r.status, r.origin)
	}
}

func TestResolve_FoundLast(t *testing.T) {
	found := connector.Availability{Detected: true, Credential: map[string]string{"token": "x"}, From: "okta-cli", Settings: map[string]string{"domain": "acme.okta.com"}}
	r := resolve(oktaInfo(), vars(), nil, ErrNotStored, found)
	if r.status != StatusReady || r.origin != OriginFound || r.from != "okta-cli" {
		t.Fatalf("got status %q origin %q why %q", r.status, r.origin, r.why)
	}
}

func TestResolve_VariablesOverrideSettings(t *testing.T) {
	item := &Item{Form: "token", Settings: map[string]string{"domain": "acme.okta.com"}, Credential: Secret{"token": "stored"}}
	r := resolve(oktaInfo(), vars("TRUSTABL_OKTA_DOMAIN", "other.okta.com"), item, nil, connector.Availability{Detected: true})
	if r.status != StatusMissing || r.credential != nil {
		t.Fatalf("status %q", r.status)
	}
	if !hasNote(r, `the stored credential was given for another domain; run "trustabl-discover connect okta" again`) {
		t.Errorf("notes %v", r.notes)
	}
}

func TestResolve_AddressEmptyDiffers(t *testing.T) {
	item := &Item{Form: "token", Settings: map[string]string{"domain": ""}, Credential: Secret{"token": "stored"}}
	r := resolve(oktaInfo(), vars("TRUSTABL_OKTA_DOMAIN", "acme.okta.com"), item, nil, connector.Availability{Detected: true})
	if r.status != StatusMissing {
		t.Fatalf("status %q", r.status)
	}
}

func TestSameAddress(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"https://git.corp.test", "https://git.corp.test", true},
		{"https://git.corp.test", " https://Git.Corp.Test/ ", true},
		{"https://corp.test/git/", "https://corp.test/git", true},
		{"https://git.corp.test", "http://git.corp.test", false},
		{"https://git.corp.test", "https://git.corp.test:8443", false},
		{"https://git.corp.test", "https://git.corp.test/x", false},
		{"https://git.corp.test", "https://dana@git.corp.test", false},
		// What is no URL, such as a domain or the name of a context, is one only as it is written.
		{"acme.okta.com", "acme.okta.com", true},
		{"acme.okta.com", " acme.okta.com ", true},
		{"prod", "Prod", false},
		{"/etc/kube/", "/etc/kube", false},
	} {
		if got := sameAddress(c.a, c.b); got != c.want {
			t.Errorf("%q and %q: %v", c.a, c.b, got)
		}
		if got := sameAddress(c.b, c.a); got != c.want {
			t.Errorf("%q and %q: %v", c.b, c.a, got)
		}
	}
}

func TestResolve_FoundForAnotherAddress(t *testing.T) {
	item := &Item{Form: "token", Settings: map[string]string{"domain": "acme.okta.com"}, Credential: Secret{}}
	found := connector.Availability{Detected: true, Credential: map[string]string{"token": "x"}, From: "okta-cli", Settings: map[string]string{"domain": "other.okta.com"}}
	r := resolve(oktaInfo(), vars("TRUSTABL_OKTA_DOMAIN", "acme.okta.com"), item, nil, found)
	if r.status != StatusMissing || r.credential != nil {
		t.Fatalf("status %q", r.status)
	}
}

func TestResolve_IncompleteVariablesDoNotFallThrough(t *testing.T) {
	item := &Item{Form: "token", Settings: map[string]string{"domain": "acme.okta.com"}, Credential: Secret{"token": "stored"}}
	r := resolve(oktaInfo(), vars("TRUSTABL_OKTA_DOMAIN", "acme.okta.com", "TRUSTABL_OKTA_KEY_ID", "i"), item, nil, connector.Availability{Detected: true})
	if r.status != StatusIncomplete || r.why != "set TRUSTABL_OKTA_PRIVATE_KEY" || r.origin != OriginEnv {
		t.Fatalf("status %q why %q origin %q", r.status, r.why, r.origin)
	}
	if r.credential["token"] != "" {
		t.Error("the item was used")
	}
}

func TestResolve_MissingSetting(t *testing.T) {
	r := resolve(oktaInfo(), vars("TRUSTABL_OKTA_TOKEN", planted()), nil, nil, connector.Availability{})
	if r.status != StatusIncomplete || r.why != "set TRUSTABL_OKTA_DOMAIN" {
		t.Fatalf("status %q why %q", r.status, r.why)
	}
}

func TestResolve_DamagedItem(t *testing.T) {
	found := connector.Availability{Detected: true, Credential: map[string]string{"token": "x"}, From: "okta-cli", Settings: map[string]string{"domain": "acme.okta.com"}}
	r := resolve(oktaInfo(), vars(), nil, ErrItemDamaged, found)
	if !hasNote(r, `the stored credential cannot be read; run "trustabl-discover connect okta" again`) {
		t.Errorf("notes %v", r.notes)
	}
	if r.status != StatusReady || r.origin != OriginFound {
		t.Errorf("status %q origin %q", r.status, r.origin)
	}
}

func TestResolve_KeychainDidNotAnswer(t *testing.T) {
	r := resolve(oktaInfo(), vars(), nil, errors.New("boom"), connector.Availability{Detected: true})
	if !hasNote(r, "the OS keychain did not answer") || r.status != StatusMissing {
		t.Errorf("status %q notes %v", r.status, r.notes)
	}
}

// Somebody stored a credential for this source, so the run says why it is not read, also
// when nothing else shows the source.
func TestResolve_KeychainLocked(t *testing.T) {
	r := resolve(oktaInfo(), vars("TRUSTABL_OKTA_DOMAIN", "acme.okta.com"), nil, ErrKeychainLocked, connector.Availability{})
	if !hasNote(r, `what was stored for it is in the OS keychain, which is locked; to open it, run "security unlock-keychain"`) || r.status != StatusMissing || r.why != "" || !r.given {
		t.Errorf("status %q why %q notes %v given %v", r.status, r.why, r.notes, r.given)
	}
	if r = resolve(oktaInfo(), vars(), nil, ErrKeychainLocked, connector.Availability{}); !r.given {
		t.Error("the source is taken for one that nobody set up")
	}
}

// Something is stored for this source and cannot be read, so its address is not known
// either. A credential in a variable that names no address may be one for that address,
// and does not go to the public server instead.
func TestResolve_StoredAddressCannotBeRead(t *testing.T) {
	info := oktaInfo()
	info.Spec.Settings[0] = connector.Field{Name: "domain", Default: "public.okta.com"}
	for _, c := range []struct {
		what   string
		vars   []string
		err    error
		status string
		why    string
	}{
		{"locked", []string{"TRUSTABL_OKTA_TOKEN", planted()}, ErrKeychainLocked, StatusIncomplete,
			"set TRUSTABL_OKTA_DOMAIN to the domain this credential is for, since the stored one cannot be read"},
		{"damaged", []string{"TRUSTABL_OKTA_TOKEN", planted()}, ErrItemDamaged, StatusIncomplete,
			"set TRUSTABL_OKTA_DOMAIN to the domain this credential is for, since the stored one cannot be read"},
		{"locked, and the address given", []string{"TRUSTABL_OKTA_TOKEN", planted(), "TRUSTABL_OKTA_DOMAIN", "public.okta.com"}, ErrKeychainLocked, StatusReady, ""},
		// These two do not say that something is stored.
		{"nothing stored", []string{"TRUSTABL_OKTA_TOKEN", planted()}, ErrNotStored, StatusReady, ""},
		{"no answer", []string{"TRUSTABL_OKTA_TOKEN", planted()}, errors.New("boom"), StatusReady, ""},
	} {
		t.Run(c.what, func(t *testing.T) {
			r := resolve(info, vars(c.vars...), nil, c.err, connector.Availability{})
			if r.status != c.status || r.why != c.why || r.origin != OriginEnv {
				t.Errorf("%q (%q) from %q, want %q (%q)", r.status, r.why, r.origin, c.status, c.why)
			}
		})
	}
}

// What was stored and is not used still sets the source up, so the run says why.
func TestResolve_StoredOneSetAsideIsGiven(t *testing.T) {
	item := &Item{Settings: map[string]string{"domain": "other.okta.com"}, Credential: Secret{"token": planted()}}
	r := resolve(oktaInfo(), vars("TRUSTABL_OKTA_DOMAIN", "acme.okta.com"), item, nil, connector.Availability{})
	if r.status != StatusMissing || !r.given || !hasNote(r, "the stored credential was given for another domain") {
		t.Errorf("with another one set: status %q, given %v, notes %v", r.status, r.given, r.notes)
	}
	info := oktaInfo()
	info.Spec.Settings[0] = connector.Field{Name: "domain", Default: "public.okta.com"}
	here := connector.Availability{Detected: true, Settings: map[string]string{"domain": "acme.okta.com"}, Credential: map[string]string{"token": "x"}, From: "okta-cli"}
	r = resolve(info, vars(), &Item{Credential: Secret{"token": planted()}}, nil, here)
	if r.origin != OriginFound || !r.given || !hasNote(r, "the stored credential was given for another domain") {
		t.Errorf("on a machine set up for another: origin %q, given %v, notes %v", r.origin, r.given, r.notes)
	}
}

func TestResolve_NoCredentialForm(t *testing.T) {
	info := connector.Info{ID: "plain", Name: "Plain"}
	r := resolve(info, vars(), nil, nil, connector.Availability{Detected: true})
	if r.status != StatusReady || r.origin != "" {
		t.Fatalf("status %q origin %q", r.status, r.origin)
	}
	r = resolve(info, vars(), nil, nil, connector.Availability{})
	if r.status != StatusNotDetected {
		t.Fatalf("status %q", r.status)
	}
}

func TestResolve_FoundCredentialOfNoForm(t *testing.T) {
	p := planted()
	found := connector.Availability{Detected: true, Credential: map[string]string{"password": p}, From: "okta-cli", Settings: map[string]string{"domain": "acme.okta.com"}}
	r := resolve(oktaInfo(), vars(), nil, nil, found)
	if r.status != StatusIncomplete || !strings.Contains(r.why, "credential") || strings.Contains(r.why, p) {
		t.Fatalf("status %q why %q", r.status, r.why)
	}
}

func TestResolve_SettingsNotInSpecDropped(t *testing.T) {
	found := connector.Availability{Detected: true, Credential: map[string]string{"token": "x"}, From: "okta-cli", Settings: map[string]string{"domain": "acme.okta.com", "region": "eu"}}
	r := resolve(oktaInfo(), vars(), nil, nil, found)
	if r.status != StatusReady {
		t.Fatalf("status %q why %q", r.status, r.why)
	}
	if _, ok := r.settings["region"]; ok {
		t.Error("region kept")
	}
}

func TestResolve_NotDetectedNoCredential(t *testing.T) {
	r := resolve(oktaInfo(), vars(), nil, ErrNotStored, connector.Availability{})
	if r.status != StatusNotDetected {
		t.Fatalf("status %q", r.status)
	}
}

// A source that was given a setting and no credential says which variables it still
// needs, for each credential it takes, whether or not this machine gives it away. A
// stored credential that has to be given once more says so, and that is all.
func TestResolve_NamesWhatIsMissing(t *testing.T) {
	const domain, client = "TRUSTABL_OKTA_DOMAIN", "TRUSTABL_OKTA_CLIENT_ID"
	const token, key = "TRUSTABL_OKTA_TOKEN", "TRUSTABL_OKTA_KEY_ID and TRUSTABL_OKTA_PRIVATE_KEY"
	address := []string{domain, "acme.okta.com"}
	here := connector.Availability{Detected: true}
	other := map[string]string{"domain": "other.okta.com"}
	elsewhere := &Item{Settings: other, Credential: Secret{"token": "x"}}
	for _, c := range []struct {
		what    string
		own     []string
		item    *Item
		itemErr error
		found   connector.Availability
		status  string
		why     string
		note    string
	}{
		{"an address", address, nil, ErrNotStored, connector.Availability{}, StatusMissing, "set " + token + ", or " + client + ", " + key, ""},
		{"an address of a source that is here", address, nil, ErrNotStored, here, StatusMissing, "set " + token + ", or " + client + ", " + key, ""},
		{"an address and a client", append(address, client, "c"), nil, ErrNotStored, connector.Availability{}, StatusMissing, "set " + token + ", or " + key, ""},
		{"a client", []string{client, "c"}, nil, ErrNotStored, connector.Availability{}, StatusMissing, "set " + domain + " and " + token + ", or " + domain + ", " + key, ""},
		{"a client, and an address that was found", []string{client, "c"}, nil, ErrNotStored,
			connector.Availability{Detected: true, Settings: map[string]string{"domain": "acme.okta.com"}}, StatusMissing, "set " + token + ", or " + key, ""},
		{"an address, and a credential for another", address, elsewhere, nil, connector.Availability{}, StatusMissing, "", "was given for another domain"},
		{"an address, and a stored credential that cannot be read", address, nil, ErrItemDamaged, connector.Availability{}, StatusMissing, "", "the stored credential cannot be read"},
		{"an address, and a login found for another", address, nil, ErrNotStored,
			connector.Availability{Detected: true, Settings: other, Credential: Secret{"token": "x"}}, StatusMissing, "set " + token + ", or " + client + ", " + key, "found on this machine was given for another domain"},
		{"an address, and a keychain with no answer", address, nil, errors.New("boom"), connector.Availability{}, StatusMissing, "set " + token + ", or " + client + ", " + key, "the OS keychain did not answer"},
		{"only a sign of the source", nil, nil, ErrNotStored, here, StatusMissing, "", ""},
		{"nothing", nil, nil, ErrNotStored, connector.Availability{}, StatusNotDetected, "", ""},
	} {
		r := resolve(oktaInfo(), vars(c.own...), c.item, c.itemErr, c.found)
		if r.status != c.status || r.why != c.why || (c.note == "") != (len(r.notes) == 0) || !hasNote(r, c.note) && c.note != "" {
			t.Errorf("%s: %s (%s), notes %v; want %s (%s), %q", c.what, r.status, r.why, r.notes, c.status, c.why, c.note)
		}
	}
	// One that takes no credential, such as a cluster of which only the name is given.
	r := resolve(clusterInfo(), vars("TRUSTABL_CLUSTER_NAME", "prod"), nil, ErrNotStored, connector.Availability{})
	if want := "set TRUSTABL_CLUSTER_ADDRESS and TRUSTABL_CLUSTER_TOKEN_FILE, or TRUSTABL_CLUSTER_CONFIG"; r.status != StatusIncomplete || r.why != want {
		t.Errorf("a name alone: %s (%s), want %s", r.status, r.why, want)
	}
}

func TestResolve_VariablesReadyWithoutDetection(t *testing.T) {
	r := resolve(oktaInfo(), vars("TRUSTABL_OKTA_DOMAIN", "acme.okta.com", "TRUSTABL_OKTA_TOKEN", "x"), nil, nil, connector.Availability{})
	if r.status != StatusReady {
		t.Fatalf("status %q", r.status)
	}
}

// clusterInfo is a source that is pointed at a cluster by its address or by a
// config file, as Kubernetes is.
func clusterInfo() connector.Info {
	return connector.Info{ID: "cluster", Name: "Cluster", Spec: connector.Spec{
		Settings:        []connector.Field{{Name: "name"}, {Name: "address"}, {Name: "token_file"}, {Name: "ca_file"}, {Name: "config"}, {Name: "context"}},
		Ways:            []connector.Way{{Needs: []string{"address", "token_file"}, Takes: []string{"ca_file"}}, {Needs: []string{"config"}, Takes: []string{"context"}}},
		AddressSettings: []string{"address", "token_file", "config", "context"},
	}}
}

// A wrong setting is named by its variable only when that is where it came from.
func TestResolve_NamesWhereAWrongSettingIs(t *testing.T) {
	info := connector.Info{ID: "cluster", Spec: connector.Spec{Settings: []connector.Field{
		{Name: "address", Required: true, Check: func(v string) string {
			if v == "bad" {
				return "must start with https://"
			}
			return ""
		}},
	}}}
	bad := map[string]string{"address": "bad"}
	for _, c := range []struct {
		what  string
		own   []string
		item  *Item
		found map[string]string
		why   string
	}{
		{"by variable", []string{"TRUSTABL_CLUSTER_ADDRESS", "bad"}, nil, map[string]string{"address": "https://a"}, "TRUSTABL_CLUSTER_ADDRESS must start with https://"},
		{"in the keychain", nil, &Item{Settings: bad}, nil, "settings.address must start with https://"},
		{"found", nil, nil, bad, "the address found on this machine must start with https://"},
	} {
		itemErr := ErrNotStored
		if c.item != nil {
			itemErr = nil
		}
		r := resolve(info, vars(c.own...), c.item, itemErr, connector.Availability{Detected: true, Settings: c.found})
		if r.status != StatusIncomplete || r.why != c.why {
			t.Errorf("%s: %s (%s), want %s", c.what, r.status, r.why, c.why)
		}
	}
}

// What was found on a machine never joins the other way somebody set, and what is
// said of a cluster that was found, such as its name, never names another one.
func TestResolve_Ways(t *testing.T) {
	const address, token, ca, config, context, name = "TRUSTABL_CLUSTER_ADDRESS", "TRUSTABL_CLUSTER_TOKEN_FILE", "TRUSTABL_CLUSTER_CA_FILE", "TRUSTABL_CLUSTER_CONFIG", "TRUSTABL_CLUSTER_CONTEXT", "TRUSTABL_CLUSTER_NAME"
	none := map[string]string{}
	home := map[string]string{"config": "/home/dana/config", "name": "lab"}
	pod := map[string]string{"address": "https://10.0.0.1", "token_file": "/run/token", "ca_file": "/run/ca", "name": "in-cluster"}
	for _, c := range []struct {
		what  string
		own   []string
		found map[string]string
		want  map[string]string // the settings of a source that is read
		why   string            // of one that is not
	}{
		{"only the tool is here", nil, none, nil, "set " + address + " and " + token + ", or " + config},
		{"found by its config", nil, home, home, ""},
		{"found from inside", nil, pod, pod, ""},
		{"an address and a config that is here", []string{address, "https://a", token, "/t"}, home, map[string]string{"address": "https://a", "token_file": "/t"}, ""},
		{"half an address and a config that is here", []string{address, "https://a"}, home, nil, "set " + token},
		{"a token and a config that is here", []string{token, "/t"}, home, nil, "set " + address},
		{"an authority and a config that is here", []string{ca, "/ca"}, home, nil, "set " + address},
		{"a config, from inside", []string{config, "/c"}, pod, map[string]string{"config": "/c"}, ""},
		{"another config", []string{config, "/c"}, home, map[string]string{"config": "/c"}, ""},
		{"another address, from inside", []string{address, "https://a", token, "/t"}, pod, map[string]string{"address": "https://a", "token_file": "/t"}, ""},
		{"another context", []string{context, "prod"}, home, map[string]string{"config": "/home/dana/config", "context": "prod"}, ""},
		{"another context, from inside", []string{context, "prod"}, pod, nil, "set " + config},
		{"a name", []string{name, "mine"}, home, map[string]string{"config": "/home/dana/config", "name": "mine"}, ""},
		{"an authority, from inside", []string{ca, "/ca"}, pod, map[string]string{"address": "https://10.0.0.1", "token_file": "/run/token", "ca_file": "/ca", "name": "in-cluster"}, ""},
		{"both", []string{address, "https://a", token, "/t", config, "/c"}, none, nil, config + " cannot be combined with " + address},
	} {
		r := resolve(clusterInfo(), vars(c.own...), nil, ErrNotStored, connector.Availability{Detected: true, Settings: c.found})
		if c.want == nil {
			if r.status != StatusIncomplete || r.why != c.why {
				t.Errorf("%s: %s (%s), want %s (%s)", c.what, r.status, r.why, StatusIncomplete, c.why)
			}
			continue
		}
		if r.status != StatusReady || !maps.Equal(r.settings, c.want) {
			t.Errorf("%s: %s (%s) with %v, want %v", c.what, r.status, r.why, r.settings, c.want)
		}
	}
}
