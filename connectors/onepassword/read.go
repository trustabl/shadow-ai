package onepassword

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/idkit"
)

const (
	// pageSize is the most records the API gives in one answer.
	pageSize = 100
	// maxFailures is how many apps, or MCP servers, in a row may fail before
	// the rest are left unread.
	maxFailures = 3
)

// ident is an identifier. The API writes it as a string, and a number is taken
// too, so a person and a machine are still tied to their use.
type ident string

// UnmarshalJSON reads a string, a number or null.
func (v *ident) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		*v = ident(strings.TrimSpace(s))
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		return errors.New("an identifier must be a string or a number")
	}
	*v = ident(n.String())
	return nil
}

// link points to a person or a machine. It is empty when there is none.
type link struct {
	ID ident `json:"identifier"`
}

// app is an AI app 1Password saw in use. A count is nil when the answer does
// not hold it.
type app struct {
	Slug     ident    `json:"slug"`
	Name     string   `json:"app_name"`
	People   *float64 `json:"people_count"`
	Uses     *float64 `json:"total_usage_count"`
	Visits   *float64 `json:"browser_visits_count"`
	Outside  *float64 `json:"desktop_usage_count"`
	LastUsed string   `json:"last_used"`
	Status   string   `json:"app_status"`
}

func (a app) valid() bool { return a.Slug != "" }

// usage is how one person used one app. It holds nothing of the project's path,
// the repository or the person's name.
type usage struct {
	Person   link      `json:"person"`
	Visits   *float64  `json:"browser_visits_count"`
	Outside  *float64  `json:"desktop_usage_count"`
	LastUsed string    `json:"last_used"`
	Surfaces []surface `json:"top_interaction_surfaces"`
}

func (usage) valid() bool { return true }

// surface is one tool or way a person used an app through.
type surface struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// server is an MCP server, by the name people gave it in their apps.
type server struct {
	Name        string   `json:"server_name"`
	Connections *float64 `json:"connections_count"`
}

func (s server) valid() bool { return s.Name != "" }

// connection is an MCP server set up in an app on a machine.
type connection struct {
	// Person is who the machine is registered to.
	Person       link   `json:"person"`
	Device       link   `json:"device"`
	AppSlug      ident  `json:"host_app_slug"`
	AppName      string `json:"host_app_name"`
	AppStatus    string `json:"host_app_status"`
	Surface      string `json:"interaction_surface"`
	LastDetected string `json:"last_detected"`

	// Server is the server's name, from the listing it was read under.
	Server string `json:"-"`
}

func (c connection) valid() bool { return c.Device.ID != "" && c.AppSlug != "" }

// person is one person of the account.
type person struct {
	ID    ident  `json:"id"`
	Email string `json:"email"`
}

func (p person) valid() bool { return p.ID != "" }

// machine is one device of the account.
type machine struct {
	ID       ident  `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"device_type"`
	OS       string `json:"operating_system"`
	Serial   string `json:"serial"`
	UUID     string `json:"hardware_uuid"`
	LastSeen string `json:"last_seen_at"`
	Owner    link   `json:"registered_owner_info"`
}

func (m machine) valid() bool { return m.ID != "" }

// record is what every kind of record can say of itself: whether it holds what
// a report cannot do without.
type record interface{ valid() bool }

var (
	// errNotAList is an answer that is not the list the API documents.
	errNotAList = connector.Problemf(connector.CodeProviderError, "1Password's answer was not the list its API documents")
	// errOddRecord is a list read to its end that held a record in a form the
	// API does not document.
	errOddRecord = connector.Problemf(connector.CodeProviderError, "1Password gave a record in a form its API does not document")
)

// list reads one of the API's lists to its end. It returns the records it could
// read and, when it could not read them all, why.
func list[T record](ctx context.Context, p *pass, api, path, template string) ([]T, error) {
	var (
		all    []T
		odd    bool
		cursor string
		seen   = map[string]bool{}
	)
	for {
		q := url.Values{"per_page": {strconv.Itoa(pageSize)}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var page struct {
			Data       *[]json.RawMessage `json:"data"`
			Pagination *struct {
				Next string `json:"next_cursor"`
			} `json:"pagination"`
		}
		_, err := p.in.Client.GetJSON(ctx, connector.Request{
			URL: p.base + path + "?" + q.Encode(), Template: template, API: api, Header: p.header,
		}, &page)
		if err != nil {
			return all, err
		}
		if page.Data == nil {
			return all, errNotAList
		}
		p.out.Read += len(*page.Data)
		for _, raw := range *page.Data {
			var row T
			if json.Unmarshal(raw, &row) != nil || !row.valid() {
				odd = true
				continue
			}
			all = append(all, row)
		}
		if page.Pagination == nil {
			// Nothing says whether there is more.
			return all, errNotAList
		}
		// The answer's own link to the next page is not followed: the key goes to
		// the address it was given for and nowhere else.
		cursor = page.Pagination.Next
		if cursor == "" {
			break
		}
		if seen[cursor] {
			return all, connector.Problemf(connector.CodeProviderError, "1Password gave the same page twice")
		}
		seen[cursor] = true
	}
	p.out.Read++
	if odd {
		return all, errOddRecord
	}
	return all, nil
}

// account is what a pass read.
type account struct {
	apps        []app
	usages      map[ident][]usage // by the app's slug
	connections []connection
	people      map[ident]person
	machines    map[ident]machine
}

// read reads the account. The lists that name people and machines come before
// the many small ones, so a pass that runs out of time can still name what it
// found.
func (p *pass) read(ctx context.Context) (*account, error) {
	acc := &account{usages: map[ident][]usage{}, people: map[ident]person{}, machines: map[ident]machine{}}

	const appsPath = "/insights/ai/apps"
	apps, err := list[app](ctx, p, apiApps, appsPath, appsPath)
	acc.apps = apps
	if err != nil && len(apps) == 0 {
		if refused, rerr := p.insightsRefused(ctx, err); refused || rerr != nil {
			return acc, rerr
		}
	}
	p.partial(err, GapApps, "Not every AI app 1Password lists could be read.")

	const serversPath = "/insights/ai/integrations"
	servers, err := list[server](ctx, p, apiServers, serversPath, serversPath)
	p.partial(err, GapServers, "Not every MCP server 1Password lists could be read.")

	if len(apps) == 0 && len(servers) == 0 {
		return acc, nil
	}

	people, err := list[person](ctx, p, apiPeople, "/people", "/people")
	p.partial(err, GapPeople, "Not every person could be read, so some of what was found names no one.")
	for _, who := range people {
		acc.people[who.ID] = who
	}
	machines, err := list[machine](ctx, p, apiMachines, "/devices", "/devices")
	p.partial(err, GapMachines, "Not every machine could be read, so some of what was found names no machine.")
	for _, m := range machines {
		acc.machines[m.ID] = m
	}

	acc.connections = p.readConnections(ctx, servers)
	p.readUsages(ctx, acc)
	return acc, nil
}

// insightsRefused tells a refusal of AI Insights as a whole from a list that
// failed. It names the gap and reports true. 1Password documents 403 for a plan
// without AI Insights and 400 for one where it is not turned on. It answers 401
// both for a key it does not take and for a feature the account does not have,
// so the key is tried on its own, and a key refused there too is the error.
func (p *pass) insightsRefused(ctx context.Context, err error) (bool, error) {
	switch {
	case connector.IsStatus(err, http.StatusBadRequest):
		idkit.Gap(p.out, p.in.Log, GapOff, connector.CodeNotLicensed, "AI Insights is not turned on in 1Password, or has collected nothing yet.")
		return true, nil
	case connector.IsStatus(err, http.StatusUnauthorized):
		_, werr := p.in.Client.Do(ctx, func() (*connector.Request, error) {
			return &connector.Request{URL: p.base + "/whoami", Template: "/whoami", API: apiPeople, Header: p.header}, nil
		})
		if connector.IsStatus(werr, http.StatusUnauthorized) {
			return true, connector.Problemf(connector.CodeCredentialRefused, "1Password refused the API key")
		}
	case !connector.IsStatus(err, http.StatusForbidden):
		return false, nil
	}
	idkit.Gap(p.out, p.in.Log, GapRefused, connector.CodeNotLicensed, "1Password refused AI Insights: the plan does not include it, the account has it disabled, or the key may not read it.")
	return true, nil
}

// partial names the gap of a list that was not read to its end. It does nothing
// when err is nil.
func (p *pass) partial(err error, gap, sentence string) {
	if err != nil {
		idkit.Gap(p.out, p.in.Log, gap, idkit.ReadCode(err), sentence)
	}
}

// each reads one list for every item, and stops when the pass has no time or
// requests left or when 1Password keeps failing. An odd record, or an item
// 1Password does not know, says nothing of the next one.
func each[T any](ctx context.Context, p *pass, items []T, gap, sentence string, one func(T) error) {
	failures := 0
	for _, item := range items {
		err := one(item)
		p.partial(err, gap, sentence)
		if err == nil || errors.Is(err, errOddRecord) || connector.IsStatus(err, http.StatusNotFound) {
			failures = 0
			continue
		}
		failures++
		if failures == maxFailures || ctx.Err() != nil || errors.Is(err, connector.ErrBudgetSpent) {
			return
		}
	}
}

// readConnections reads where each MCP server is set up.
func (p *pass) readConnections(ctx context.Context, servers []server) []connection {
	var all []connection
	each(ctx, p, servers, GapConnections, "Where some MCP servers are set up could not be read.", func(s server) error {
		if none(s.Connections) {
			// Only apps marked ignored, or machines left out of AI Insights, have
			// it, and 1Password does not list those.
			return nil
		}
		rows, err := list[connection](ctx, p, apiServers,
			"/insights/ai/integrations/"+url.PathEscape(s.Name)+"/connections",
			"/insights/ai/integrations/{server}/connections")
		for _, c := range rows {
			c.Server = s.Name
			all = append(all, c)
		}
		return err
	})
	return all
}

// readUsages reads who used each app.
func (p *pass) readUsages(ctx context.Context, acc *account) {
	each(ctx, p, acc.apps, GapAppPeople, "Who uses some AI apps could not be read.", func(a app) error {
		if none(a.People) && none(a.Uses) {
			return nil
		}
		rows, err := list[usage](ctx, p, apiApps,
			"/insights/ai/apps/"+url.PathEscape(string(a.Slug))+"/person_usages",
			"/insights/ai/apps/{app}/person_usages")
		acc.usages[a.Slug] = append(acc.usages[a.Slug], rows...)
		if a.Status == statusIgnored && connector.IsStatus(err, http.StatusNotFound) {
			// 1Password leaves the use of an ignored app out, which is a gap of
			// every pass.
			return nil
		}
		return err
	})
}

// none reports whether the answer says a count is zero. A count it does not
// hold says nothing.
func none(count *float64) bool { return count != nil && *count == 0 }

// some reports whether the answer says a count is above zero.
func some(count *float64) bool { return count != nil && *count > 0 }
