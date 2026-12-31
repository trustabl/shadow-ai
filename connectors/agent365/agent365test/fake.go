// Package agent365test is a fake of the Microsoft Graph calls the Agent 365
// connector makes, for its tests: Microsoft Entra ID's token
// endpoint, the Agent 365 registry's packages and their details, Entra Agent ID's
// agent identities with their owners and sponsors, and users by their id. It serves recorded responses
// shaped from the examples on Microsoft Learn (testdata), for a sample tenant whose
// HR helper is the Copilot Studio sample's. Nothing here is a real tenant's.
package agent365test

import (
	"embed"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
)

// The sample tenant: the Copilot Studio sample's, so both connectors read one
// tenant.
const (
	SampleTenant       = "72f988bf-86f1-41af-91ab-2d7cd011db47"
	SampleClientID     = "44445555-eeee-6666-ffff-7777aaaa8888"
	SampleClientSecret = "fake-agent365-client-secret-for-tests-only"
	// SampleToken is the Graph token the fake hands out and checks.
	SampleToken = "fake-graph-token-for-tests-only"
	// SampleHRHelperBot is HR helper's bot id, the Copilot Studio sample's.
	SampleHRHelperBot = "5f3c9a1e-7b2d-4e8f-9a6c-1d2e3f4a5b6c"
	// The sample's agent identities.
	SampleHRHelperIdentity = "1b7313c4-05d0-4a08-88e3-7b76c003a0a2"
	SampleSalesIdentity    = "2c8424d5-16e1-4b19-99f4-8c87d114b1b3"
	SampleOrphanIdentity   = "3d9535e6-27f2-4c2a-8a05-9d98e225c2c4"
	// SampleNorthwindBot is the partner agent's bot id.
	SampleNorthwindBot = "7d1f3c2a-9b8e-4c6d-a5f4-3e2d1c0b9a87"
)

//go:embed testdata/*.json
var recorded embed.FS

// Fake is the fake's state: what it refuses, and what it was asked.
type Fake struct {
	// Unlicensed makes the registry refuse, as for a tenant with no Agent 365 licence.
	Unlicensed bool
	// SponsorsForbidden refuses sponsors, as for an app without
	// AgentIdentity.ReadWrite.All.
	SponsorsForbidden bool
	// IdentitiesForbidden refuses Entra Agent ID.
	IdentitiesForbidden bool
	// IdentitiesFail and RegistryFail answer 503, as Graph does when it is busy.
	IdentitiesFail bool
	RegistryFail   bool
	// DetailsForbidden refuses every package's details.
	DetailsForbidden bool
	// UsersForbidden is an app without User.ReadBasic.All: owners and sponsors
	// come with no mail or user name, and a user is refused.
	UsersForbidden bool
	// OwnersGone answers 404 for every identity's owners, as for identities deleted
	// since the list was read.
	OwnersGone bool
	// OwnersFail is an identity id whose owners answer 500, as for one identity
	// Graph fails to read while the others answer.
	OwnersFail string
	// Empty serves a tenant with nothing in it: no packages and no identities.
	Empty bool

	mu    sync.Mutex
	asked []string
}

// Server is the fake on a local address.
type Server struct {
	*httptest.Server
	Fake *Fake
}

// NewServer serves f. Close it when done.
func NewServer(f *Fake) *Server { return &Server{Server: httptest.NewServer(Handler(f)), Fake: f} }

// Sample is the fake with the sample tenant, refusing nothing.
func Sample() *Fake { return &Fake{} }

// Asked is every path the fake was asked, in order.
func (f *Fake) Asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

func graphError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
}

// users are the registry owners the sample names, by id.
var users = map[string]string{
	"ce4770b3-70b2-4a38-a242-76631e9f7408": "hr.owner@corp.test",
	"c8e256da-843d-4005-acdd-74ede0a23b01": "sam@corp.test",
}

// hideUsers gives each user of a list of owners or sponsors with no mail and no
// user name, as Graph does to an app that may not read users.
func hideUsers(raw []byte) []byte {
	var list struct {
		Context string           `json:"@odata.context"`
		Value   []map[string]any `json:"value"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return raw
	}
	for _, o := range list.Value {
		if o["@odata.type"] == "#microsoft.graph.user" {
			o["mail"], o["userPrincipalName"] = nil, nil
		}
	}
	out, _ := json.Marshal(list)
	return out
}

// newStatus are the catalog statuses added after unknownFutureValue, which
// Graph names only to a request that asks for them.
var newStatus = regexp.MustCompile(`"(catalogStatus": ?)"(blocked|notActivated)"`)

// serve writes a recording, its Graph addresses turned into the fake's own.
func serve(w http.ResponseWriter, r *http.Request, name string, change ...func([]byte) []byte) {
	raw, err := recorded.ReadFile("testdata/" + name)
	if err != nil {
		graphError(w, http.StatusNotFound, "Request_ResourceNotFound", "Resource does not exist.")
		return
	}
	for _, c := range change {
		raw = c(raw)
	}
	if r.Header.Get("Prefer") != "include-unknown-enum-members" {
		raw = newStatus.ReplaceAll(raw, []byte(`"${1}"unknownFutureValue"`))
	}
	body := strings.ReplaceAll(string(raw), "https://graph.microsoft.com", "http://"+r.Host)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

const (
	packagesPath   = "/v1.0/copilot/admin/catalog/packages"
	identitiesPath = "/v1.0/servicePrincipals/microsoft.graph.agentIdentity"
)

// Handler serves the fake.
func Handler(f *Fake) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.asked = append(f.asked, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		if r.Method == http.MethodPost && r.URL.Path == "/"+SampleTenant+"/oauth2/v2.0/token" {
			if r.ParseForm() != nil || r.PostForm.Get("grant_type") != "client_credentials" ||
				r.PostForm.Get("client_id") != SampleClientID || r.PostForm.Get("client_secret") != SampleClientSecret {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"invalid_client","error_description":"AADSTS7000215: Invalid client secret provided."}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"token_type": "Bearer", "expires_in": 3599, "access_token": SampleToken})
			return
		}
		if r.Method != http.MethodGet {
			graphError(w, http.StatusMethodNotAllowed, "Request_BadRequest", "Only reads are served.")
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+SampleToken {
			graphError(w, http.StatusUnauthorized, "InvalidAuthenticationToken", "Access token is empty or invalid.")
			return
		}
		p := r.URL.Path
		switch {
		case p == packagesPath && f.RegistryFail, p == identitiesPath && f.IdentitiesFail:
			graphError(w, http.StatusServiceUnavailable, "serviceNotAvailable", "The service is temporarily unavailable.")
		case (p == packagesPath || p == identitiesPath) && f.Empty:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"value":[]}`))
		case p == packagesPath:
			if f.Unlicensed {
				graphError(w, http.StatusForbidden, "Forbidden", "The tenant has no license for this API.")
				return
			}
			if r.URL.Query().Get("$skiptoken") == "page-2" {
				serve(w, r, "packages-2.json")
			} else {
				serve(w, r, "packages-1.json")
			}
		case strings.HasPrefix(p, packagesPath+"/"):
			if f.Unlicensed || f.DetailsForbidden {
				graphError(w, http.StatusForbidden, "Forbidden", "The tenant has no license for this API.")
				return
			}
			serve(w, r, "package-"+strings.TrimPrefix(p, packagesPath+"/")+".json")
		case p == identitiesPath:
			if f.IdentitiesForbidden {
				graphError(w, http.StatusForbidden, "Authorization_RequestDenied", "Insufficient privileges to complete the operation.")
				return
			}
			serve(w, r, "identities.json")
		case strings.HasPrefix(p, "/v1.0/servicePrincipals/") && strings.Contains(p, "/microsoft.graph.agentIdentity/"):
			id, role, _ := strings.Cut(strings.TrimPrefix(p, "/v1.0/servicePrincipals/"), "/microsoft.graph.agentIdentity/")
			if f.IdentitiesForbidden || (role == "sponsors" && f.SponsorsForbidden) {
				graphError(w, http.StatusForbidden, "Authorization_RequestDenied", "Insufficient privileges to complete the operation.")
				return
			}
			if role == "owners" && f.OwnersFail != "" && strings.EqualFold(id, f.OwnersFail) {
				graphError(w, http.StatusInternalServerError, "InternalServerError", "Something went wrong.")
				return
			}
			if role == "owners" && f.OwnersGone {
				graphError(w, http.StatusNotFound, "Request_ResourceNotFound", "Resource does not exist.")
				return
			}
			if role != "owners" && role != "sponsors" {
				graphError(w, http.StatusNotFound, "Request_ResourceNotFound", "Resource does not exist.")
				return
			}
			if _, err := recorded.ReadFile("testdata/" + role + "-" + id + ".json"); err != nil {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"value":[]}`))
				return
			}
			if f.UsersForbidden {
				serve(w, r, role+"-"+id+".json", hideUsers)
				return
			}
			serve(w, r, role+"-"+id+".json")
		case strings.HasPrefix(p, "/v1.0/users/"):
			id := strings.TrimPrefix(p, "/v1.0/users/")
			mail, ok := users[id]
			switch {
			case f.UsersForbidden:
				graphError(w, http.StatusForbidden, "Authorization_RequestDenied", "Insufficient privileges to complete the operation.")
			case !ok:
				graphError(w, http.StatusNotFound, "Request_ResourceNotFound", "Resource does not exist.")
			default:
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "mail": mail, "userPrincipalName": mail})
			}
		default:
			graphError(w, http.StatusNotFound, "Request_ResourceNotFound", "Resource does not exist.")
		}
	})
}
