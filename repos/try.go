package repos

import (
	"context"
	"net/http"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
)

// Try lists the repos of an organization, as Sync begins. It reads no repo and clones
// nothing, so it tells whether the credential works and no more (connector.Trier). One
// organization that can be listed is enough.
func (c *Connector) Try(ctx context.Context, in connector.Input) (*connector.Output, error) {
	h, err := c.p.open(in, newSession(in, c.p.id, c.now, c.sleep))
	if err != nil {
		return nil, err
	}
	defer h.forget()
	var first error
	for _, org := range in.List(OrgsSetting) {
		l, err := h.repos(ctx, org)
		if err == nil || l.Records > 0 {
			return &connector.Output{Read: l.Records + 1}, nil
		}
		if first == nil {
			first = err
		}
		if fatal(err) && !(c.p.loginPerOrg && syncCode(err) == connector.CodeCredentialRefused) {
			break
		}
	}
	if connector.IsStatus(first, http.StatusNotFound) {
		// The name of a source ends in what it reads, such as "GitLab group repos".
		words := strings.Fields(c.Info().Name)
		return nil, connector.Problemf(connector.CodeProviderError,
			"there is no such %s, or this credential may not see it (404)", words[len(words)-2])
	}
	return nil, first
}
