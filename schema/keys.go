package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
)

// ReasonKey is why a key is refused.
const ReasonKey = "is not a key in a form the schema allows"

// The forms of key. A key names one thing so that two connectors that see the
// same thing can be matched to each other. A key is form, a colon and the
// form's value, except an arn, which is the ARN itself.
const (
	KeyEmail         = "email"
	KeyDisplayName   = "display-name"
	KeyDeviceSerial  = "device-serial"
	KeyDeviceUUID    = "device-uuid"
	KeyDeviceMDM     = "device-mdm"
	KeyDeviceName    = "device-name"
	KeySig           = "sig"
	KeyProcessName   = "process-name"
	KeyOAuth         = "oauth"
	KeyOAuthClient   = "oauth-client"
	KeyEntraObject   = "entra-object"
	KeyEntraApp      = "entra-app"
	KeyARN           = "arn"
	KeyResource      = "resource"
	KeyPlatform      = "platform"
	KeyRepo          = "repo"
	KeyRepoCandidate = "repo-candidate"
	KeyImage         = "image"
	KeyCred          = "cred"
	KeyGrant         = "grant"
)

// maxKeyLen is in bytes.
const maxKeyLen = 1024

// maxKeys is the most keys one observation may carry.
const maxKeys = 32

var (
	guidShape     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	arnShape      = regexp.MustCompile(`^arn:aws(-[a-z]+)*:[a-z0-9-]{1,63}:[a-z0-9-]{0,63}:[0-9]{0,12}:[A-Za-z0-9_+=,.@:/-]{1,900}$`)
	deviceIDShape = regexp.MustCompile(`^dev_[0-9a-f]{16}$`)
	agentKeyForms = []string{KeySig, KeyProcessName, KeyOAuth, KeyOAuthClient, KeyEntraObject, KeyEntraApp, KeyARN, KeyResource, KeyPlatform, KeyRepo, KeyImage}
	primaryRankOf = map[string]int{KeyRepo: 1, KeyEntraObject: 2, KeyEntraApp: 3, KeyPlatform: 4, KeyARN: 4, KeyResource: 4, KeySig: 5, KeyOAuth: 6}
)

// ParseKey reads a key and gives its form, or false when it is not a key the
// schema allows. There is one spelling of each key and any other is refused.
//
//	email:<address>
//	display-name:<64 lowercase hex>        a hash of the name, never the name
//	device-serial:<64 lowercase hex>       a hash of the serial, never the serial
//	device-uuid:<64 lowercase hex>
//	device-mdm:<provider>:<id>
//	device-name:<device name>
//	sig:<signature id>@dev_<16 hex>
//	process-name:<name>
//	oauth:<client id>:<address>            the same as an oauth fingerprint
//	oauth-client:<provider>:<client id>
//	entra-object:<guid>, entra-app:<guid>
//	arn:aws...                             the ARN itself
//	resource:<provider>:<id>
//	platform:<platform>:<id>               the same as a platform fingerprint
//	repo:<host/path>:<file>#<agent id>    a repo fingerprint with its symbol
//	repo-candidate: repo:<host/path>       a repo that may hold the agent
//	image:sha256:<64 lowercase hex>        the same as an image fingerprint
//	cred:<provider>:<id>, grant:<provider>:<id>
func ParseKey(s string) (form string, ok bool) {
	form, ok = keyForm(s)
	if !ok {
		return "", false
	}
	return form, true
}

func keyForm(s string) (string, bool) {
	if len(s) > maxKeyLen {
		return "", false
	}
	if arnShape.MatchString(s) {
		return KeyARN, !arnHoldsCredential(s)
	}
	prefix, rest, found := strings.Cut(s, ":")
	if !found || rest == "" {
		return "", false
	}
	switch prefix {
	case KeyEmail:
		return prefix, ValidPerson(rest)
	case KeyDisplayName, KeyDeviceSerial, KeyDeviceUUID:
		return prefix, sha256Shape.MatchString(rest)
	case KeyDeviceMDM, KeyResource, KeyCred, KeyGrant:
		provider, id, ok := strings.Cut(rest, ":")
		return prefix, ok && checkSlug(provider) == "" && checkOpaque(id) == ""
	case KeyDeviceName:
		return prefix, validDevice(rest)
	case KeySig:
		id, device, ok := cutLast(rest, "@")
		return prefix, ok && signatureShape.MatchString(id) && !looksSecret(id) && deviceIDShape.MatchString(device)
	case KeyProcessName:
		return prefix, checkShortLabel(rest) == ""
	case KeyOAuth, KeyPlatform, KeyImage:
		fp, ok := ParseFingerprint(s)
		return prefix, ok && fp.Kind == prefix
	case KeyOAuthClient:
		provider, client, ok := strings.Cut(rest, ":")
		return prefix, ok && checkSlug(provider) == "" && checkClientID(client) == ""
	case KeyEntraObject, KeyEntraApp:
		return prefix, guidShape.MatchString(rest)
	case KeyRepo:
		if strings.Contains(rest, ":") {
			fp, ok := ParseFingerprint(s)
			return prefix, ok && fp.Kind == FingerprintRepo && fp.Symbol != ""
		}
		if len(rest) > maxRepoLen || !repoShape.MatchString(rest) || strings.HasSuffix(rest, ".git") {
			return "", false
		}
		return KeyRepoCandidate, true
	}
	return "", false
}

// arnHoldsCredential reports whether an ARN bears a credential's mark. A
// resource id in an ARN can look random, so only the marks count, as for a
// resource key. A user and password before a host can start any part of it.
func arnHoldsCredential(s string) bool {
	if credentialMark(s) {
		return true
	}
	for i := 1; i < len(s); i++ {
		if (s[i-1] == ':' || s[i-1] == '/') && userinfo.MatchString(s[i:]) {
			return true
		}
	}
	return false
}

func cutLast(s, sep string) (before, after string, ok bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return "", "", false
	}
	return s[:i], s[i+len(sep):], true
}

// IsAgentKeyForm reports whether a key of this form can identify an agent.
func IsAgentKeyForm(form string) bool {
	return slices.Contains(agentKeyForms, form)
}

// PrimaryKey is the key an agent is known by: the best ranked of keys, with a
// tie going to the smallest in byte order. The ranks are repo, entra-object,
// entra-app, then platform, arn and resource together, sig, oauth. It is false
// when no key ranks.
func PrimaryKey(keys []string) (string, bool) {
	best, bestRank := "", 0
	for _, k := range keys {
		form, ok := ParseKey(k)
		if !ok {
			continue
		}
		rank, ranked := primaryRankOf[form]
		if !ranked {
			continue
		}
		if bestRank == 0 || rank < bestRank || (rank == bestRank && k < best) {
			best, bestRank = k, rank
		}
	}
	return best, bestRank != 0
}

// AgentID is the id of the agent known by primaryKey: dsc_ and 16 hex.
func AgentID(primaryKey string) string {
	return "dsc_" + digestHex("agent|"+primaryKey)
}

// DeviceID is the id of the machine named by key: dev_ and 16 hex.
func DeviceID(key string) string {
	return "dev_" + digestHex("device|"+key)
}

func digestHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:16]
}

// What a report says it could not read, in not_covered. They use a dot and not
// a colon, which the gap rule has no room for.
const (
	GapSignaturesStale    = "signatures_stale"
	GapSkippedSpecialFile = "skipped_special_file"
	GapSkippedPlaceholder = "skipped_placeholder"
	GapSkippedCap         = "skipped_cap"
	GapScanDeadline       = "scan_deadline"
	// GapNoFullDiskAccess is a folder that macOS keeps from a program until the
	// app that runs it has Full Disk Access. It stands beside the denied read.
	GapNoFullDiskAccess = "no_full_disk_access"
)

// GapReadDenied is the gap for a class of path the collector was not allowed to read.
func GapReadDenied(pathClass string) string {
	return "read_denied." + pathClass
}

// GapKeyConflict is the gap for two things of one key form that disagreed.
func GapKeyConflict(form string) string {
	return "key_conflict." + form
}
