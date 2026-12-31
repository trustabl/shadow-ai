package repos

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
)

// tryKit is one code host with two organizations of a repo each, and no git program. It
// gives the paths that were asked. A path that refused picks is answered with 401.
func tryKit(t *testing.T, id string, refused func(path string) bool) (*Connector, connector.Input, *[]string) {
	t.Helper()
	k := syncNewKit(t, id, newFakeClock(sesStart()))
	for _, org := range []string{"acme", "other"} {
		k.put(org, fakeRepo{Name: "bot", Files: syncAgentFiles})
	}
	asked := &[]string{}
	client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r.URL.Path)
		if refused != nil && refused(r.URL.Path) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		k.handler.ServeHTTP(w, r)
	}))
	c := k.conn(func(context.Context, Target) (*Found, error) {
		t.Error("a repo was scanned")
		return &Found{}, nil
	})
	c.git = gitCloner{git: "no-such-git-program-for-tests"}
	return c, passInput(t, map[string]string{"orgs": "acme,other"}, k.cred, nil, client), asked
}

// A trial lists the repos of one organization. It opens no repo and needs no git.
func TestTry_ListsOneOrganization(t *testing.T) {
	for _, id := range syncProviderIDs {
		t.Run(id, func(t *testing.T) {
			c, in, asked := tryKit(t, id, nil)
			out, err := c.Try(context.Background(), in)
			if err != nil || out == nil || out.Read == 0 {
				t.Fatalf("out = %+v, err = %v", out, err)
			}
			if len(*asked) != 1 || !strings.Contains((*asked)[0], "acme") {
				t.Errorf("asked %v, want one list of acme", *asked)
			}
		})
	}
}

// An organization with no repo still shows that the login works.
func TestTry_AnEmptyOrganization(t *testing.T) {
	k := syncNewKit(t, GitLabID, newFakeClock(sesStart()))
	k.put("acme", fakeRepo{Name: "bot", Files: syncAgentFiles})
	client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	}))
	out, err := k.conn(nil).Try(context.Background(), passInput(t, map[string]string{"orgs": "acme"}, k.cred, nil, client))
	if err != nil || out.Read == 0 {
		t.Errorf("out = %+v, err = %v", out, err)
	}
}

// A name with a typing error is the likeliest reason for a 404.
func TestTry_NoSuchOrganization(t *testing.T) {
	for id, word := range map[string]string{GitHubID: "organization", GitLabID: "group", BitbucketID: "workspace", AzureDevOpsID: "organization"} {
		k := syncNewKit(t, id, newFakeClock(sesStart()))
		client := routedClient(t, http.NotFoundHandler())
		_, err := k.conn(nil).Try(context.Background(), passInput(t, map[string]string{"orgs": "acme"}, k.cred, nil, client))
		p := connector.ProblemOf(err)
		if want := "there is no such " + word + ", or this credential may not see it (404)"; p == nil || p.Code != connector.CodeProviderError || p.Message != want {
			t.Errorf("%s: %+v, want %q", id, p, want)
		}
	}
}

func TestTry_Refused(t *testing.T) {
	for _, id := range syncProviderIDs {
		t.Run(id, func(t *testing.T) {
			c, in, asked := tryKit(t, id, func(string) bool { return true })
			_, err := c.Try(context.Background(), in)
			if p := connector.ProblemOf(err); err == nil || p == nil || p.Code != connector.CodeCredentialRefused {
				t.Fatalf("err = %v, want %s", err, connector.CodeCredentialRefused)
			}
			// Only an Azure DevOps token can be good for one organization and not for another.
			if two := slices.ContainsFunc(*asked, func(p string) bool { return strings.Contains(p, "other") }); two != (id == AzureDevOpsID) {
				t.Errorf("asked %v", *asked)
			}
		})
	}
}

// One organization that can be listed is enough, whatever the others say.
func TestTry_AnotherOrganizationWorks(t *testing.T) {
	c, in, _ := tryKit(t, AzureDevOpsID, func(p string) bool { return strings.HasPrefix(p, "/acme/") })
	if _, err := c.Try(context.Background(), in); err != nil {
		t.Errorf("err = %v", err)
	}
	c, in, _ = tryKit(t, GitHubID, nil)
	in.Settings = map[string]string{"orgs": "no-such-organization,acme"}
	if _, err := c.Try(context.Background(), in); err != nil {
		t.Errorf("after an unknown organization: %v", err)
	}
}
