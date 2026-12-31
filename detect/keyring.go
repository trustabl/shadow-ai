package detect

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
)

// InteractiveTimeout is the keychain time limit for a caller with a person at
// the terminal, long enough to answer an unlock dialog.
const InteractiveTimeout = 2 * time.Minute

// Service is the keychain service name every item is stored under.
const Service = "trustabl-discover"

const (
	maxItemBytes   = 2000
	maxDecodeBytes = 8 << 10
	defaultTimeout = 10 * time.Second
	availAccount   = "availability-check"
	openLocked     = `; to open it, run "security unlock-keychain"`
)

var (
	// ErrNotStored means the keychain holds nothing for the connector.
	ErrNotStored = errors.New("detect: nothing is stored for this connector")
	// ErrNoKeychain means the OS keychain cannot be used. Use variables.
	ErrNoKeychain = errors.New("detect: the OS keychain is not available, so use variables instead")
	// ErrKeychainLocked means the keychain holds something for the connector, and is
	// locked with nobody to open it.
	ErrKeychainLocked = fmt.Errorf("detect: the OS keychain is locked: %w", ErrNoKeychain)
	// ErrItemTooLarge means the credential does not fit in a keychain item.
	ErrItemTooLarge = errors.New("detect: the credential is too large for the OS keychain")
	// ErrItemDamaged means a stored item is not one this tool wrote.
	ErrItemDamaged = errors.New("detect: the stored credential cannot be read, run connect again")

	// ErrKeychainTimeout means a keychain call did not answer in time. The
	// call may still finish later, so an item may or may not have changed.
	ErrKeychainTimeout = errors.New("detect: the OS keychain did not answer in time")
)

// Item is what is stored for one connector. One with no credential holds
// settings alone, and may name no form.
type Item struct {
	Form       string
	Settings   map[string]string
	Credential Secret
}

// Keyring stores one item per connector id.
type Keyring interface {
	// Available reports whether the keychain can be used. When it cannot,
	// the string is a short reason. It never holds a value.
	Available() (bool, string)
	// Locked reports whether the keychain is there but locked, and nobody can open
	// it from here, as on a Mac over SSH. It then still says what it does not hold
	// (ErrNotStored), but gives no item (ErrKeychainLocked) and takes none.
	Locked() bool
	Get(id string) (Item, error)
	Set(id string, item Item) error
	Delete(id string) error
}

// KeyringOptions tunes NewKeyring. Zero values pick the defaults.
type KeyringOptions struct {
	// Timeout limits each call. Zero is 10 seconds. A caller with a person
	// at the terminal passes InteractiveTimeout, so the person can answer an
	// unlock dialog.
	Timeout time.Duration
	// Bus says whether the OS keychain can be reached. Nil checks for a
	// D-Bus session where that matters and says yes elsewhere.
	Bus func() (bool, string)
	// Locked says whether the OS keychain is locked with nobody to open it. Nil asks
	// the OS. It is called once, and only when an answer depends on it.
	Locked func() bool
}

// Seams for tests.
var (
	getFn    = keyring.Get
	setFn    = keyring.Set
	deleteFn = keyring.Delete
)

type osKeyring struct {
	timeout time.Duration
	bus     func() (bool, string)
	locked  func() bool

	mu   sync.Mutex
	down bool
}

// NewKeyring returns a Keyring over the OS keychain.
func NewKeyring(o KeyringOptions) Keyring {
	k := &osKeyring{timeout: o.Timeout, bus: o.Bus}
	if k.timeout <= 0 {
		k.timeout = defaultTimeout
	}
	if k.bus == nil {
		k.bus = defaultBus
	}
	if o.Locked == nil {
		o.Locked = keychainLocked
	}
	k.locked = sync.OnceValue(o.Locked)
	return k
}

var (
	osOnce sync.Once
	osKey  Keyring
)

// OSKeyring returns the keychain of this machine. One value is shared, so
// a keychain that stops answering is skipped for the rest of the process.
func OSKeyring() Keyring {
	osOnce.Do(func() { osKey = NewKeyring(KeyringOptions{}) })
	return osKey
}

func (k *osKeyring) isDown() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.down
}

// call runs fn with the time limit. It returns ErrNoKeychain when the bus is
// down, and ErrKeychainTimeout when this call or an earlier one timed out.
func (k *osKeyring) call(fn func() (string, error)) (string, error) {
	if k.isDown() {
		return "", ErrKeychainTimeout
	}
	if up, _ := k.bus(); !up {
		return "", ErrNoKeychain
	}
	type result struct {
		val string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := fn()
		ch <- result{v, err}
	}()
	timer := time.NewTimer(k.timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.val, r.err
	case <-timer.C:
		k.mu.Lock()
		k.down = true
		k.mu.Unlock()
		return "", ErrKeychainTimeout
	}
}

// mapErr turns a go-keyring error into one of ours. Its text is dropped.
func (k *osKeyring) mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrKeychainTimeout):
		return ErrKeychainTimeout
	case errors.Is(err, keyring.ErrNotFound):
		return ErrNotStored
	case errors.Is(err, keyring.ErrSetDataTooBig):
		return ErrItemTooLarge
	case !errors.Is(err, ErrNoKeychain) && k.locked():
		return ErrKeychainLocked
	default:
		return ErrNoKeychain
	}
}

func (k *osKeyring) Locked() bool {
	if k.isDown() {
		return false
	}
	up, _ := k.bus()
	return up && k.locked()
}

func (k *osKeyring) Available() (bool, string) {
	if k.isDown() {
		return false, "the OS keychain did not answer"
	}
	if up, why := k.bus(); !up {
		return false, why
	}
	get := getFn // read here, so a call left running never reads the variable
	_, err := k.call(func() (string, error) { return get(Service, availAccount) })
	switch {
	case err != nil && k.Locked():
		return false, "it is locked" + openLocked // it says too that it holds no such item
	case err == nil, errors.Is(err, keyring.ErrNotFound):
		return true, ""
	case errors.Is(err, ErrKeychainTimeout):
		return false, "the OS keychain did not answer"
	default:
		return false, "the OS keychain refused the request"
	}
}

func (k *osKeyring) Get(id string) (Item, error) {
	get := getFn
	val, err := k.call(func() (string, error) { return get(Service, id) })
	if err != nil {
		return Item{}, k.mapErr(err)
	}
	return decodeItem([]byte(val))
}

func (k *osKeyring) Set(id string, item Item) error {
	b, err := encodeItem(item)
	if err != nil {
		return err
	}
	set := setFn
	_, err = k.call(func() (string, error) { return "", set(Service, id, string(b)) })
	return k.mapErr(err)
}

func (k *osKeyring) Delete(id string) error {
	del := deleteFn
	_, err := k.call(func() (string, error) { return "", del(Service, id) })
	return k.mapErr(err)
}

var (
	formNameRE  = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	fieldNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
)

// wireItem is the stored shape. It uses plain maps so a Secret that hides
// itself when marshaled cannot change what is stored.
type wireItem struct {
	Version    int               `json:"version"`
	Form       string            `json:"form"`
	Settings   map[string]string `json:"settings"`
	Credential map[string]string `json:"credential"`
}

func (w wireItem) valid() bool {
	settingsAlone := w.Form == "" && len(w.Credential) == 0
	if w.Version != 1 || !settingsAlone && !formNameRE.MatchString(w.Form) {
		return false
	}
	for k := range w.Settings {
		if !fieldNameRE.MatchString(k) {
			return false
		}
	}
	for k := range w.Credential {
		if !fieldNameRE.MatchString(k) {
			return false
		}
	}
	return true
}

func encodeItem(item Item) ([]byte, error) {
	w := wireItem{
		Version:    1,
		Form:       item.Form,
		Settings:   map[string]string{},
		Credential: map[string]string{},
	}
	for k, v := range item.Settings {
		w.Settings[k] = v
	}
	for k, v := range item.Credential {
		w.Credential[k] = v
	}
	if !w.valid() {
		return nil, ErrItemDamaged
	}
	b, err := json.Marshal(w)
	if err != nil {
		return nil, ErrItemDamaged
	}
	if len(b) > maxItemBytes {
		return nil, ErrItemTooLarge
	}
	return b, nil
}

func decodeItem(b []byte) (Item, error) {
	if len(b) > maxDecodeBytes {
		return Item{}, ErrItemDamaged
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var w wireItem
	if err := dec.Decode(&w); err != nil {
		return Item{}, ErrItemDamaged
	}
	if _, err := dec.Token(); err != io.EOF {
		return Item{}, ErrItemDamaged
	}
	if !w.valid() {
		return Item{}, ErrItemDamaged
	}
	item := Item{Form: w.Form, Settings: w.Settings, Credential: Secret(w.Credential)}
	if item.Settings == nil {
		item.Settings = map[string]string{}
	}
	if item.Credential == nil {
		item.Credential = Secret{}
	}
	return item, nil
}
