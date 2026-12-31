package detect

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func planted() string { return "tok-" + strconv.Itoa(os.Getpid()) }

func upBus() (bool, string) { return true, "" }

func newTestKeyring(t *testing.T) Keyring {
	t.Helper()
	keyring.MockInit()
	return NewKeyring(KeyringOptions{Bus: upBus, Locked: func() bool { return false }})
}

// Every credential that an earlier version stored is under this name. It is the
// product's name, not the command's.
func TestKeyring_ServiceName(t *testing.T) {
	if Service != "trustabl-discover" {
		t.Errorf("the service is %q, so no stored credential would be found again", Service)
	}
}

func TestKeyring_RoundTrip(t *testing.T) {
	k := newTestKeyring(t)
	want := Item{Form: "token", Settings: map[string]string{"domain": "acme.okta.com"}, Credential: Secret{"token": planted()}}
	if err := k.Set("okta", want); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, err := k.Get("okta")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Form != want.Form || got.Settings["domain"] != "acme.okta.com" || got.Credential["token"] != want.Credential["token"] || len(got.Credential) != 1 || len(got.Settings) != 1 {
		t.Fatalf("round trip changed the item")
	}
	if err := k.Delete("okta"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := k.Get("okta"); !errors.Is(err, ErrNotStored) {
		t.Fatalf("Get after Delete: %v", err)
	}
	if err := k.Delete("okta"); !errors.Is(err, ErrNotStored) {
		t.Fatalf("second Delete: %v", err)
	}
}

func TestKeyring_StoresUnderServiceAndID(t *testing.T) {
	k := newTestKeyring(t)
	if err := k.Set("okta", Item{Form: "token", Credential: Secret{"token": planted()}}); err != nil {
		t.Fatal(err)
	}
	raw, err := keyring.Get(Service, "okta")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, `"version":1`) || !strings.Contains(raw, `"form":"token"`) {
		t.Fatalf("stored value has the wrong shape")
	}
}

func TestKeyring_TooLarge(t *testing.T) {
	k := newTestKeyring(t)
	err := k.Set("okta", Item{Form: "token", Credential: Secret{"token": strings.Repeat("a", 2100)}})
	if !errors.Is(err, ErrItemTooLarge) {
		t.Fatalf("got %v", err)
	}
	if _, err := keyring.Get(Service, "okta"); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("something was stored")
	}
}

func TestKeyring_UnavailableWhenGetFails(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	t.Cleanup(keyring.MockInit)
	k := NewKeyring(KeyringOptions{Bus: upBus, Locked: func() bool { return false }})
	ok, why := k.Available()
	if ok || why == "" {
		t.Fatalf("Available = %v, %q", ok, why)
	}
	if _, err := k.Get("okta"); !errors.Is(err, ErrNoKeychain) {
		t.Fatalf("got %v", err)
	}
}

func TestKeyring_BusDown(t *testing.T) {
	keyring.MockInit()
	k := NewKeyring(KeyringOptions{Bus: func() (bool, string) { return false, "no D-Bus session" }})
	ok, why := k.Available()
	if ok || why != "no D-Bus session" {
		t.Fatalf("Available = %v, %q", ok, why)
	}
	if _, err := k.Get("okta"); !errors.Is(err, ErrNoKeychain) {
		t.Fatalf("Get: %v", err)
	}
	if err := k.Set("okta", Item{Form: "token", Credential: Secret{"token": planted()}}); !errors.Is(err, ErrNoKeychain) {
		t.Fatalf("Set: %v", err)
	}
	if err := k.Delete("okta"); !errors.Is(err, ErrNoKeychain) {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := keyring.Get(Service, "okta"); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("the store was reached")
	}
}

// Over SSH a Mac says of a locked keychain what it does not hold, and gives and takes
// nothing.
func TestKeyring_Locked(t *testing.T) {
	keyring.MockInit()
	refused := errors.New("exit status 36")
	oldGet, oldSet, oldDelete := getFn, setFn, deleteFn
	t.Cleanup(func() { getFn, setFn, deleteFn = oldGet, oldSet, oldDelete })
	getFn = func(_, id string) (string, error) {
		if id == "okta" {
			return "", refused
		}
		return "", keyring.ErrNotFound
	}
	setFn = func(_, _, _ string) error { return refused }
	deleteFn = func(_, _ string) error { return refused }
	asked := 0
	k := NewKeyring(KeyringOptions{Bus: upBus, Locked: func() bool { asked++; return true }})
	if _, err := k.Get("github"); !errors.Is(err, ErrNotStored) || asked != 0 {
		t.Fatalf("an item it does not hold: %v, asked %d times", err, asked)
	}
	if ok, why := k.Available(); ok || !strings.Contains(why, "security unlock-keychain") || !k.Locked() {
		t.Fatalf("Available = %v, %q, Locked = %v", ok, why, k.Locked())
	}
	item := Item{Form: "token", Credential: Secret{"token": planted()}}
	_, got := k.Get("okta")
	for name, err := range map[string]error{"Get": got, "Set": k.Set("github", item), "Delete": k.Delete("okta")} {
		if !errors.Is(err, ErrKeychainLocked) || !errors.Is(err, ErrNoKeychain) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if asked != 1 {
		t.Errorf("asked %d times, want once", asked)
	}
	down := NewKeyring(KeyringOptions{Bus: func() (bool, string) { return false, "no D-Bus session" }, Locked: func() bool { return true }})
	if ok, why := down.Available(); ok || why != "no D-Bus session" || down.Locked() {
		t.Errorf("with no keychain: %v, %q, locked %v", ok, why, down.Locked())
	}
}

func TestKeyring_CallTimesOut(t *testing.T) {
	keyring.MockInit()
	old := getFn
	getFn = func(service, user string) (string, error) {
		time.Sleep(2 * time.Second)
		return "", keyring.ErrNotFound
	}
	t.Cleanup(func() { getFn = old })
	k := NewKeyring(KeyringOptions{Timeout: 50 * time.Millisecond, Bus: upBus})
	start := time.Now()
	if _, err := k.Get("okta"); !errors.Is(err, ErrKeychainTimeout) {
		t.Fatalf("got %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("Get waited too long")
	}
	// The keychain is now down for good: later calls return at once.
	getFn = old
	start = time.Now()
	if _, err := k.Get("okta"); !errors.Is(err, ErrKeychainTimeout) {
		t.Fatalf("second Get: %v", err)
	}
	if err := k.Set("okta", Item{Form: "token", Credential: Secret{"token": planted()}}); !errors.Is(err, ErrKeychainTimeout) {
		t.Fatalf("Set after timeout: %v", err)
	}
	ok, why := k.Available()
	if ok || why != "the OS keychain did not answer" {
		t.Fatalf("Available = %v, %q", ok, why)
	}
	if _, err := keyring.Get(Service, "okta"); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("a call reached the store after the timeout")
	}
	if time.Since(start) > 40*time.Millisecond {
		t.Fatalf("later calls were not immediate")
	}
}

func TestKeyring_MarshalsPlainCredential(t *testing.T) {
	// Item must encode through the wire struct, not through Secret's own
	// marshaling, so the stored value holds the real credential.
	b, err := encodeItem(Item{Form: "token", Credential: Secret{"token": "abc123"}})
	if err != nil || !strings.Contains(string(b), `"token":"abc123"`) {
		t.Fatalf("encode: %v", err)
	}
}

func TestKeyring_SettingsAloneNeedNoForm(t *testing.T) {
	b, err := encodeItem(Item{Settings: map[string]string{"regions": "us-east-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := decodeItem(b); err != nil || got.Form != "" || got.Settings["regions"] != "us-east-1" || len(got.Credential) != 0 {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := encodeItem(Item{Credential: Secret{"token": "x"}}); !errors.Is(err, ErrItemDamaged) {
		t.Errorf("a credential with no form: %v", err)
	}
}

func TestDecodeItem_Refuses(t *testing.T) {
	secretish := "zq9x7w5v3u1"
	cases := map[string]string{
		"truncated":     `{`,
		"too big":       `{"version":1,"form":"token","settings":{},"credential":{"token":"` + strings.Repeat("q", 9<<10) + `"}}`,
		"version":       `{"version":2,"form":"token","settings":{},"credential":{"token":"` + secretish + `"}}`,
		"unknown field": `{"version":1,"form":"token","settings":{},"credential":{"token":"` + secretish + `"},"extra":"` + secretish + `"}`,
		"form name":     `{"version":1,"form":"Token","settings":{},"credential":{"token":"` + secretish + `"}}`,
		"no form":       `{"version":1,"form":"","settings":{},"credential":{"token":"` + secretish + `"}}`,
		"field name":    `{"version":1,"form":"token","settings":{},"credential":{"Token":"` + secretish + `"}}`,
		"setting name":  `{"version":1,"form":"token","settings":{"Domain":"` + secretish + `"},"credential":{}}`,
		"number value":  `{"version":1,"form":"token","settings":{},"credential":{"token":123456789}}`,
		"trailing":      `{"version":1,"form":"token","settings":{},"credential":{"token":"` + secretish + `"}} {}`,
	}
	for name, in := range cases {
		_, err := decodeItem([]byte(in))
		if !errors.Is(err, ErrItemDamaged) {
			t.Errorf("%s: got %v", name, err)
			continue
		}
		// Structural words such as "credential" may appear in the fixed
		// text, so look for the values: the planted run, filler, digits.
		msg := err.Error()
		for _, v := range []string{secretish, "qqqqqq", "123456"} {
			if strings.Contains(msg, v) {
				t.Errorf("%s: error text holds input bytes", name)
			}
		}
	}
}

func TestKeyring_TimeoutOnSetAndDelete(t *testing.T) {
	keyring.MockInit()
	oldSet, oldDel := setFn, deleteFn
	setFn = func(service, user, pw string) error { time.Sleep(2 * time.Second); return nil }
	deleteFn = func(service, user string) error { time.Sleep(2 * time.Second); return nil }
	t.Cleanup(func() { setFn, deleteFn = oldSet, oldDel })
	k := NewKeyring(KeyringOptions{Timeout: 50 * time.Millisecond, Bus: upBus})
	item := Item{Form: "token", Credential: Secret{"token": planted()}}
	if err := k.Set("okta", item); !errors.Is(err, ErrKeychainTimeout) {
		t.Fatalf("Set: %v", err)
	}
	if err := k.Delete("okta"); !errors.Is(err, ErrKeychainTimeout) {
		t.Fatalf("Delete: %v", err)
	}
}

func TestInteractiveTimeout(t *testing.T) {
	if InteractiveTimeout != 2*time.Minute {
		t.Errorf("InteractiveTimeout = %v", InteractiveTimeout)
	}
}
