package chromeenterprise

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/googleauth"
	"github.com/trustabl/shadow-ai/connectors/internal/idkit"
)

// list is one of the API's two lists: how it is asked for, and what is said
// when it cannot be read.
type list struct {
	name, records, orderBy string
	pageSize               int
	// fields is Google's read mask. It names only what a record type below
	// holds, so nothing else is sent.
	fields     string
	scope, gap string
	what       string
}

var browserList = list{
	name: "chromeBrowsers", records: "chromeBrowsers", pageSize: 50,
	fields: "nextPageToken,chromeBrowsers(browserPermanentId,virtualDeviceId,machineName,serialNumber,osPlatform,osVersion," +
		"lastStatusReportTime,lastActivityTime,annotatedUser,extensionCount,deviceIdentifiersHistory/deviceIdCollision," +
		"browsers(channel,lastStatusReportTime,profiles(chromeSignedInUserEmail,lastStatusReportTime," +
		"extensions(extensionId,version,permissions,disabled,installType,configuredAppPolicy))))",
	scope: scopeBrowsers, gap: GapBrowsers, what: "managed browsers",
}

var profileList = list{
	// The default order is by the last report, which moves while it is read.
	name: "profiles", records: "chromeBrowserProfiles", orderBy: "profile_id", pageSize: 200,
	fields: "nextPageToken,chromeBrowserProfiles(profilePermanentId,userEmail,userId,deviceInfo(affiliatedDeviceId,hostname,machine)," +
		"browserChannel,osPlatformType,lastStatusReportTime,reportingData/extensionData(extensionId,version,permissions,isDisabled,installationType))",
	scope: scopeProfiles, gap: GapProfiles, what: "managed profiles",
}

// machine is a machine whose Chrome is enrolled.
type machine struct {
	PermanentID     string `json:"browserPermanentId"`
	VirtualDeviceID string `json:"virtualDeviceId"`
	Name            string `json:"machineName"`
	SerialNumber    string `json:"serialNumber"`
	OSPlatform      string `json:"osPlatform"`
	OSVersion       string `json:"osVersion"`
	ReportedAt      string `json:"lastStatusReportTime"`
	ActiveAt        string `json:"lastActivityTime"`
	AnnotatedUser   string `json:"annotatedUser"`
	// ExtensionCount is how many extensions Google counts here, listed or not.
	ExtensionCount string `json:"extensionCount"`
	Identifiers    struct {
		Collision bool `json:"deviceIdCollision"`
	} `json:"deviceIdentifiersHistory"`
	Browsers []struct {
		Channel    string `json:"channel"`
		ReportedAt string `json:"lastStatusReportTime"`
		Profiles   []struct {
			Email      string      `json:"chromeSignedInUserEmail"`
			ReportedAt string      `json:"lastStatusReportTime"`
			Extensions []extension `json:"extensions"`
		} `json:"profiles"`
	} `json:"browsers"`
}

// profile is a managed profile, wherever it is.
type profile struct {
	PermanentID string `json:"profilePermanentId"`
	Email       string `json:"userEmail"`
	UserID      string `json:"userId"`
	Device      struct {
		// ID is Google's id of an enrolled machine.
		ID       string `json:"affiliatedDeviceId"`
		Hostname string `json:"hostname"`
		Machine  string `json:"machine"`
	} `json:"deviceInfo"`
	Channel    string `json:"browserChannel"`
	OSPlatform string `json:"osPlatformType"`
	ReportedAt string `json:"lastStatusReportTime"`
	Reporting  struct {
		Extensions []extension `json:"extensionData"`
	} `json:"reportingData"`
}

// extension is one extension in a profile. The two lists name two of its fields
// differently, and only the browser list has the policy.
type extension struct {
	ID               string   `json:"extensionId"`
	Version          string   `json:"version"`
	Permissions      []string `json:"permissions"`
	Disabled         bool     `json:"disabled"`
	IsDisabled       bool     `json:"isDisabled"`
	InstallType      string   `json:"installType"`
	InstallationType string   `json:"installationType"`
	Policy           string   `json:"configuredAppPolicy"`
}

// os is the machine's system as the report names it, or "".
func (m machine) os() string {
	switch p := strings.ToLower(m.OSPlatform); {
	case strings.HasPrefix(p, "win"):
		return "windows"
	case strings.HasPrefix(p, "mac"):
		return "darwin"
	case strings.HasPrefix(p, "linux"):
		return "linux"
	}
	return ""
}

// phone reports whether the profile is on a phone or tablet, where Chrome has no
// extensions.
func (p profile) phone() bool {
	return slices.Contains([]string{"android", "ios", "ipados"}, strings.ToLower(p.OSPlatform))
}

var macSerial = regexp.MustCompile(`^[A-Z0-9]{8,14}$`)

// serial is the machine's serial number. Chrome sends one from Windows only,
// but on a Mac the id it enrolls with is the Mac's serial number.
func (m machine) serial() string {
	if m.SerialNumber == "" && m.os() == "darwin" && macSerial.MatchString(m.VirtualDeviceID) {
		return m.VirtualDeviceID
	}
	return m.SerialNumber
}

// read reads one list page by page and gives each record to keep. What a list
// had before a page failed is kept, and the list's gap says it is not all.
func read[T any](ctx context.Context, p *pass, l list, keep func(T)) error {
	refused := "The service account cannot read the " + l.what + ": grant it domain-wide delegation of " +
		strings.TrimPrefix(l.scope, "https://www.googleapis.com/auth/") + ", and act as an admin who may read them."
	token, ok, err := p.signIn.Token(ctx, l.scope)
	if err != nil {
		return err
	}
	if !ok {
		idkit.Gap(p.out, p.in.Log, l.gap, connector.CodeMissingPermission, refused)
		return nil
	}
	template := "/v1/customers/{customer}/" + l.name
	q := url.Values{"pageSize": {strconv.Itoa(l.pageSize)}, "fields": {l.fields}}
	if l.orderBy != "" {
		q.Set("orderBy", l.orderBy)
	}
	seen := map[string]bool{}
	for {
		var page map[string]json.RawMessage
		_, err := p.in.Client.GetJSON(ctx, connector.Request{
			URL:      p.base + "/v1/customers/" + url.PathEscape(p.customer) + "/" + l.name + "?" + q.Encode(),
			Template: template, API: API, Header: http.Header{"Authorization": {"Bearer " + token}},
		}, &page)
		if err != nil {
			switch why := googleauth.Refusal(err, apiTitle, "the "+l.what); {
			case why == "":
				idkit.Gap(p.out, p.in.Log, l.gap, connector.CodeMissingPermission, refused)
				return nil
			case why != "-":
				idkit.Gap(p.out, p.in.Log, l.gap, connector.CodeMissingPermission, why)
				return nil
			case p.customer == "my_customer" && connector.IsStatus(err, http.StatusBadRequest, http.StatusNotFound):
				idkit.Gap(p.out, p.in.Log, l.gap, idkit.ReadCode(err), "The "+l.what+" could not be read: "+connector.ProblemOf(err).Message+
					". Google may not take my_customer for this list, so set customer to the account's customer ID and run again.")
				return nil
			}
			return err
		}
		var records []T
		var next string
		if unreadable(page[l.records], &records) || unreadable(page["nextPageToken"], &next) {
			return connector.Problemf(connector.CodeProviderError, "Google's answer was not the list its API documents")
		}
		for _, r := range records {
			keep(r)
		}
		if next == "" {
			p.out.Read++
			return nil
		}
		if seen[next] {
			idkit.Gap(p.out, p.in.Log, l.gap, connector.CodePartial, "Google sent the same page of the "+l.what+" twice, so the rest was not read.")
			return nil
		}
		seen[next] = true
		q.Set("pageToken", next)
	}
}

// unreadable reports whether a field is there and is not what into takes.
func unreadable(raw json.RawMessage, into any) bool {
	return len(raw) > 0 && json.Unmarshal(raw, into) != nil
}
