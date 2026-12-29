// Package chrometest is a stand-in for the Chrome Management API in tests: the
// list of managed browsers and the list of managed profiles, as Google
// documents them, behind the token endpoint of googleauthtest. It only serves
// reads, and every value it makes up is plainly synthetic.
package chrometest

import (
	"crypto"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/trustabl/shadow-ai/connectors/internal/googleauth/googleauthtest"
	"github.com/trustabl/shadow-ai/signatures"
)

// Scopes are the two read-only scopes, for the browsers and for the profiles.
var Scopes = []string{
	"https://www.googleapis.com/auth/chrome.management.browsers.readonly",
	"https://www.googleapis.com/auth/chrome.management.profiles.readonly",
}

// The two lists, as the path names them.
const (
	Browsers = "chromeBrowsers"
	Profiles = "profiles"
)

// Fake is a stand-in company with managed Chrome. Set its fields before Handler
// is served; they are not locked.
type Fake struct {
	// Issuer gives the service account its access tokens. A company that has
	// more than one Google source shares one.
	*googleauthtest.Issuer
	// Records are the records of each list, in the order they are served.
	Records map[string][]map[string]any
	// PageSize caps a page, when it is smaller than the request's.
	PageSize int
	// Disabled refuses every call as a project without the API enabled does.
	Disabled bool
	// NoAlias refuses my_customer for a list.
	NoAlias map[string]bool
	// FailFrom answers a list with 503 from this page on, counted from 1.
	FailFrom map[string]int
	// Repeat gives every page of a list the same next page token.
	Repeat map[string]bool
	// EveryField answers with whole records, whatever the read mask names.
	EveryField bool

	mu    sync.Mutex
	asked []url.Values
}

// Asked is the query of every list request so far, in order.
func (f *Fake) Asked() []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

// Handler serves the token endpoint at /token and the lists under /v1.
func (f *Fake) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", f.Issuer.Token)
	f.Lists(mux)
	return mux
}

// Lists adds the two lists to mux.
func (f *Fake) Lists(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/customers/{customer}/chromeBrowsers", f.list(Browsers, "chromeBrowsers", Scopes[0], 50, 50))
	mux.HandleFunc("GET /v1/customers/{customer}/profiles", f.list(Profiles, "chromeBrowserProfiles", Scopes[1], 100, 200))
}

func (f *Fake) list(name, records, scope string, usual, most int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f.mu.Lock()
		f.asked = append(f.asked, q)
		f.mu.Unlock()
		scopes, ok := f.Issuer.Scopes(r)
		switch {
		case !ok:
			refuse(w, 401, "UNAUTHENTICATED", "ACCESS_TOKEN_EXPIRED")
			return
		case f.Disabled:
			refuse(w, 403, "PERMISSION_DENIED", "SERVICE_DISABLED")
			return
		case !slices.Contains(scopes, scope):
			refuse(w, 403, "PERMISSION_DENIED", "ACCESS_TOKEN_SCOPE_INSUFFICIENT")
			return
		case f.NoAlias[name] && r.PathValue("customer") == "my_customer":
			refuse(w, 400, "INVALID_ARGUMENT", "")
			return
		}
		size := usual
		if n, err := strconv.Atoi(q.Get("pageSize")); err == nil && n > 0 {
			size = min(n, most)
		}
		if f.PageSize > 0 {
			size = min(size, f.PageSize)
		}
		start, _ := strconv.Atoi(q.Get("pageToken"))
		if at := f.FailFrom[name]; at > 0 && start/size+1 >= at {
			refuse(w, 503, "UNAVAILABLE", "")
			return
		}
		all := f.Records[name]
		start = min(start, len(all))
		end := min(start+size, len(all))
		page := map[string]any{}
		if start < end {
			page[records] = all[start:end]
		}
		if end < len(all) {
			page["nextPageToken"] = strconv.Itoa(end)
		}
		if f.Repeat[name] {
			page["nextPageToken"] = "0"
		}
		var body any
		raw, _ := json.Marshal(page)
		_ = json.Unmarshal(raw, &body)
		if mask := q.Get("fields"); mask != "" && !f.EveryField {
			body = keep(body, parseMask(mask))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}
}

// refuse answers as Google's newer APIs do, with the reason in the details.
func refuse(w http.ResponseWriter, status int, name, reason string) {
	e := map[string]any{"code": status, "message": "Made up for a test.", "status": name}
	if reason != "" {
		e["details"] = []any{map[string]any{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": reason, "domain": "googleapis.com"}}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": e})
}

// node is a read mask: the fields named under a field. One with none under it
// keeps everything.
type node map[string]node

// parseMask reads Google's fields parameter, such as a,b(c,d/e).
func parseMask(s string) node {
	root := node{}
	var group func(into node)
	group = func(into node) {
		for s != "" {
			end := strings.IndexAny(s, ",()")
			if end < 0 {
				end = len(s)
			}
			at := into
			if end > 0 {
				for _, name := range strings.Split(s[:end], "/") {
					if at[name] == nil {
						at[name] = node{}
					}
					at = at[name]
				}
			}
			s = s[end:]
			if strings.HasPrefix(s, "(") {
				s = s[1:]
				group(at)
			}
			if s == "" {
				return
			}
			closed := s[0] == ')'
			s = s[1:]
			if closed {
				return
			}
		}
	}
	group(root)
	return root
}

func keep(v any, mask node) any {
	if len(mask) == 0 {
		return v
	}
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for name, under := range mask {
			if x, ok := v[name]; ok {
				out[name] = keep(x, under)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = keep(x, mask)
		}
		return out
	}
	return v
}

// Private stands in every field of the sample that a source must never keep:
// descriptions, home pages, names and folders.
const Private = "not-for-the-report"

// The sample's extensions: a coding agent the signatures know, and one nobody
// knows. The first id is read from the signatures, the one place that holds
// such ids.
var ClaudeID = extensionOf("claude-chrome")

const UnknownID = "abcdefghijklmnopabcdefghijklmnop"

func extensionOf(product string) string {
	b, err := signatures.Embedded()
	if err != nil {
		panic(err)
	}
	p, ok := b.ProductByID(product)
	if !ok || len(p.Browser) == 0 {
		panic("chrometest: the signatures name no browser extension for " + product)
	}
	return p.Browser[0]
}

// Extension is an extension as the browser list gives it.
func Extension(id, version, how, policy string, disabled bool, permissions ...string) map[string]any {
	return map[string]any{
		"extensionId": id, "version": version, "permissions": permissions, "disabled": disabled,
		"installType": how, "configuredAppPolicy": "CONFIGURED_APP_POLICY_" + policy,
		"extensionName": Private, "description": Private, "homepageUri": "https://" + Private + ".example/a?b=c",
		"appType": "EXTENSION", "manifestVersion": 3,
	}
}

// ProfileExtension is an extension as the profile list gives it.
func ProfileExtension(id, version, how string, disabled bool, permissions ...string) map[string]any {
	return map[string]any{
		"extensionId": id, "version": version, "permissions": permissions, "isDisabled": disabled, "installationType": how,
		"name": Private, "description": Private, "homepageUri": "https://" + Private + ".example/a?b=c",
		"extensionType": "EXTENSION", "manifestVersion": 3, "isWebstoreExtension": true,
	}
}

// BrowserProfile is a profile in a machine's browser.
func BrowserProfile(email string, at time.Time, extensions ...map[string]any) map[string]any {
	return map[string]any{
		"id": `C:\Users\` + Private + `\Profile 1`, "profileName": Private, "chromeSignedInUserEmail": email,
		"lastStatusReportTime": at.Format(time.RFC3339Nano), "extensions": extensions,
	}
}

// Machine is an enrolled machine with one browser. More fields are set on what
// it returns.
func Machine(id, name, platform, version string, at time.Time, profiles ...map[string]any) map[string]any {
	m := map[string]any{
		"name": "customers/C0123abcd/chromeBrowsers/" + id, "browserPermanentId": id, "machineName": name,
		"osPlatform": platform, "osVersion": version, "osPlatformVersion": platform + " " + version, "osArchitecture": "x86_64",
		"orgUnitId": "03ph8a2z1", "annotatedNotes": Private, "annotatedLocation": Private, "annotatedAssetId": Private,
		"lastActivityTime": at.Format(time.RFC3339Nano), "extensionCount": "0",
		"lastDeviceUsers": []any{map[string]any{"userName": Private + "@corp.test"}},
	}
	if len(profiles) > 0 {
		m["lastStatusReportTime"] = at.Format(time.RFC3339Nano)
		m["extensionCount"] = "2"
		m["browsers"] = []any{map[string]any{
			"browserVersion": "143.0.7499.110", "channel": "CHANNEL_STABLE",
			"executablePath": "/" + Private + "/chrome", "lastStatusReportTime": at.Format(time.RFC3339Nano), "profiles": profiles,
		}}
	}
	return m
}

// Profile is a managed profile. With no extensions it reports none, as one
// without profile reporting does.
func Profile(id, email, userID string, at time.Time, extensions ...map[string]any) map[string]any {
	p := map[string]any{
		"name": "customers/C0123abcd/profiles/" + id, "profilePermanentId": id, "profileId": Private, "displayName": Private,
		"userEmail": email, "userId": userID, "affiliationState": "UNAFFILIATED_GENERIC", "browserChannel": "stable",
		"browserVersion": "143.0.7499.110", "osPlatformType": "Windows", "osVersion": "10.0.26100", "annotatedUser": Private,
		"lastStatusReportTime": at.Format(time.RFC3339Nano), "extensionCount": strconv.Itoa(len(extensions)),
	}
	if len(extensions) > 0 {
		p["reportingData"] = map[string]any{
			"browserExecutablePath": "/" + Private + "/chrome", "profilePath": "/" + Private + "/Default",
			"policyData": []any{map[string]any{"name": Private, "value": Private}}, "extensionData": extensions,
		}
	}
	return p
}

// On puts a managed profile on an enrolled machine.
func On(p map[string]any, machineID, name string) map[string]any {
	p["affiliationState"] = "AFFILIATED_CLOUD_MANAGED"
	p["deviceInfo"] = map[string]any{"affiliatedDeviceId": machineID, "hostname": name, "machine": name, "deviceType": "CHROME_BROWSER"}
	return p
}

// The people of the sample and their Directory ids.
const (
	Dana, DanaID = "dana@corp.test", "100000000000000000001"
	Lee, LeeID   = "lee@corp.test", "100000000000000000002"
	Sam          = "sam@corp.test"
)

// Demo is a small company: Dana's Windows machine and Sam's Mac are enrolled
// and report, a Linux machine is enrolled and reports nothing, and Lee has a
// managed profile on a machine nobody enrolled.
func Demo(publicKey crypto.PublicKey, now time.Time) *Fake {
	return For(googleauthtest.NewIssuer(publicKey, Scopes...), now)
}

// For is Demo behind an issuer that other sources share.
func For(issuer *googleauthtest.Issuer, now time.Time) *Fake {
	at := now.Add(-3 * time.Hour).UTC().Truncate(time.Second)
	dana := Machine("b1f0a0e2-0001-4c11-9a01-000000000001", "WIN-0077", "Windows", "10.0.26100", at,
		BrowserProfile("Dana@corp.test", at,
			Extension(ClaudeID, "1.0.36", "ADMIN", "SHOULD_FORCE", false, "debugger", "nativeMessaging", "scripting", "tabs", "<all_urls>"),
			Extension(UnknownID, "2.4.1", "NORMAL", "NONE", false, "storage")))
	dana["serialNumber"] = "PF3KX0AB"
	dana["annotatedUser"] = Dana
	sam := Machine("b1f0a0e2-0002-4c11-9a01-000000000002", "Sams-MacBook-Pro.local", "Mac OS X", "15.2.0", at,
		BrowserProfile(Sam, at, Extension(ClaudeID, "1.0.31", "NORMAL", "SHOULD_BLOCK", true, "scripting", "https://*.corp.test/wiki/*?q=1")))
	// Chrome enrolls a Mac under its serial number and sends no other.
	sam["virtualDeviceId"] = "FIXTURESN0001"
	linux := Machine("b1f0a0e2-0003-4c11-9a01-000000000003", "build-07", "Linux", "6.8.0", at)
	return &Fake{Issuer: issuer, Records: map[string][]map[string]any{
		Browsers: {dana, sam, linux},
		Profiles: {
			On(Profile("p-0001", Dana, DanaID, at, ProfileExtension(ClaudeID, "1.0.36", "ADMIN", false, "scripting", "tabs")),
				"b1f0a0e2-0001-4c11-9a01-000000000001", "WIN-0077"),
			Profile("p-0002", Lee, LeeID, at,
				ProfileExtension(ClaudeID, "1.0.36", "NORMAL", false, "scripting", "tabs"),
				ProfileExtension(UnknownID, "2.4.1", "NORMAL", false, "storage")),
			Profile("p-0003", "kim@corp.test", "100000000000000000003", at),
		},
	}}
}
