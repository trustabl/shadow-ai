package fleet

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/signatures"
)

const (
	// pageSize is how many hosts one request asks for. A server may send fewer.
	pageSize = 25
	// maxPageBody is the most one page of hosts may weigh.
	maxPageBody = 64 << 20
)

// New returns the Fleet connector.
func New() connector.Connector { return fleetConnector{} }

// Sync reads the host list page by page and maps each host. Only a failure on
// the first page is an error. A later failure is a gap and the pass keeps what
// it has.
func (fleetConnector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	bundle := in.Signatures
	if bundle == nil {
		b, err := signatures.Embedded()
		if err != nil {
			return nil, connector.Problemf(connector.CodeProviderError, "the signatures could not be loaded")
		}
		bundle = b
	}
	base, err := in.Client.BaseURL(in.Settings["url"])
	if err != nil {
		return nil, connector.Problemf(connector.CodeUnreachable, "the url setting is not usable: %v", err)
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+in.Credential["token"])

	out := &connector.Output{}
	seen := map[uint64]bool{}
	leftOut := 0
	complete := false
	for page := 0; ; page++ {
		var body struct {
			Hosts *[]host `json:"hosts"`
		}
		_, err := in.Client.GetJSON(ctx, connector.Request{
			URL:      hostsURL(base, page),
			Template: hostsPath,
			API:      apiName,
			Header:   header,
			MaxBody:  maxPageBody,
		}, &body)
		if err == nil && body.Hosts == nil {
			err = connector.Problemf(connector.CodeProviderError, "the answer is not a Fleet host list")
		}
		if err != nil {
			if page == 0 {
				return nil, err
			}
			out.AddGap("hosts", gapReason(err))
			break
		}
		if len(*body.Hosts) == 0 {
			complete = true
			break
		}
		// Only a host id not seen before counts as progress. A page without one
		// means the server sends the same hosts for every page, or hosts with no
		// id, so paging stops before it maps them again.
		var fresh []host
		progress := false
		for _, h := range *body.Hosts {
			if h.ID != 0 {
				if seen[h.ID] {
					continue
				}
				seen[h.ID] = true
				progress = true
			}
			fresh = append(fresh, h)
		}
		if !progress {
			out.AddGap("hosts", connector.CodePartial)
			break
		}
		for _, h := range fresh {
			m := mapHost(h, bundle, in.Now)
			out.Observations = append(out.Observations, m.Observations...)
			out.Read += m.Read
			out.Apps = append(out.Apps, m.Apps...)
			for range m.Nameless {
				out.LeaveOut()
			}
			leftOut += m.LeftOut
			if m.NoSoftware {
				out.AddGap("host-software", connector.CodeNotVisible)
			}
		}
	}
	if complete {
		out.Read++
	}
	if leftOut > 0 {
		out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
	return out, nil
}

// hostsURL is the address of one page of the host list under base.
func hostsURL(base *url.URL, page int) string {
	q := url.Values{}
	q.Set("disable_issues", "true")
	q.Set("order_direction", "asc")
	q.Set("order_key", "id")
	q.Set("page", strconv.Itoa(page))
	q.Set("per_page", strconv.Itoa(pageSize))
	q.Set("populate_software", "without_vulnerability_details")
	return base.String() + hostsPath + "?" + q.Encode()
}

// gapReason is the reason code for a page that could not be read.
func gapReason(err error) string {
	if errors.Is(err, connector.ErrBudgetSpent) {
		return connector.CodeBudgetSpent
	}
	if p := connector.ProblemOf(err); p != nil && p.Code != "" {
		return p.Code
	}
	return connector.CodeProviderError
}
