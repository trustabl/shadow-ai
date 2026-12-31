package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/awsread"
)

// SigningName is the name the AgentCore control plane is signed for. It is not
// the host's prefix (bedrock-agentcore-control): AWS's service model names it,
// and the connector's id is the same name.
const SigningName = ID

// errMorePages means a listing held more pages than one pass reads.
var errMorePages = fmt.Errorf("more pages than one read takes")

// region reads the control plane in one region.
type region struct {
	aws  *awsread.Client
	name string
	// mcpRuntimes are the ARNs of the region's runtimes that serve MCP.
	mcpRuntimes map[string]bool
}

// do sends one request with no body and decodes the answer into out. template
// is the path with its ids written {id}, for errors and the interaction log.
func (r *region) do(ctx context.Context, method, path, template string, query url.Values, out any) error {
	return r.aws.Do(ctx, method, path, template, query, nil, nil, out)
}

// pages calls a list operation until it has no next token, handing each page to
// read, which returns the page's next token. It reports whether the listing was
// read to its end. A listing that gives a token it gave before would never end:
// it is cut as the page cap cuts one (errMorePages).
func (r *region) pages(ctx context.Context, method, path, template string, read func(page []byte) (string, error)) (bool, error) {
	next := ""
	tokens := map[string]bool{}
	for range maxPages {
		q := url.Values{"maxResults": {fmt.Sprint(pageSize)}}
		if next != "" {
			q.Set("nextToken", next)
		}
		var raw json.RawMessage
		if err := r.do(ctx, method, path, template, q, &raw); err != nil {
			return false, err
		}
		token, err := read(raw)
		if err != nil {
			return false, connector.Problemf(connector.CodeProviderError, "the provider's answer was not the JSON its API documents")
		}
		if token == "" {
			return true, nil
		}
		if tokens[token] {
			return false, errMorePages
		}
		tokens[token] = true
		next = token
	}
	return false, errMorePages
}

func refused(err error) bool { return connector.IsStatus(err, http.StatusForbidden) }
func gone(err error) bool    { return connector.IsStatus(err, http.StatusNotFound) }
