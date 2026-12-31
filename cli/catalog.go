package cli

import (
	"fmt"
	"io"
	"runtime"
	"sort"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
)

// codeScanInfo describes the code scan, which runs in this program rather
// than as a connector. Its Tested value is the one its report entry uses. The
// scan has run over real repos, so it reads live on every system.
func codeScanInfo() connector.Info {
	return connector.Info{
		ID:       code.ConnectorID,
		Name:     "Code scan",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleRisk, connector.RoleControl},
		Category: connector.CategoryCode,
		Free:     true,
		Mode:     connector.ModeSnapshot,
		Tested:   connector.Tested{Date: "2026-12-17", Tenant: connector.TenantOwn},
	}
}

// hostOS is the system this program runs on, as runtime.GOOS names it. The
// endpoint scan's test status depends on it, so tests replace it.
var hostOS = runtime.GOOS

// endpointTested is the live check of the endpoint scan on goos, a runtime.GOOS
// value. The scan has run on real Windows, Linux and macOS machines, so it reads
// untested on any other system.
func endpointTested(goos string) connector.Tested {
	switch goos {
	case "windows", "linux":
		return connector.Tested{Date: "2026-12-16", Tenant: connector.TenantOwn}
	case "darwin":
		return connector.Tested{Date: "2026-12-31", Tenant: connector.TenantOwn}
	}
	return connector.Tested{}
}

// endpointScanInfo describes the scan of this machine. Its Tested value is
// the one its report entry uses, and it follows the system this program runs
// on.
func endpointScanInfo() connector.Info {
	return connector.Info{
		ID:       endpointID,
		Name:     "This machine",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleControl},
		Category: connector.CategoryEndpoint,
		Free:     true,
		Mode:     connector.ModeSnapshot,
		Tested:   endpointTested(hostOS),
	}
}

// scanUse says how a scan built into this program runs, for somebody who wants to
// connect it. It is empty for any other source.
func scanUse(id string) string {
	switch id {
	case code.ConnectorID:
		return "The code scan is built in, so there is nothing to connect. A run scans the repo it starts in, or those you name with --repo PATH."
	case endpointID:
		return "The machine scan is built in, so there is nothing to connect. Every run scans this machine, unless a flag leaves it out."
	}
	return ""
}

// catalog is every source this build knows: the registry's connectors and the
// two scans, in id order. A nil registry gives the scans only.
func catalog(reg *connector.Registry) []connector.Info {
	infos := []connector.Info{codeScanInfo(), endpointScanInfo()}
	if reg != nil {
		for _, c := range reg.All() {
			infos = append(infos, c.Info())
		}
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].ID < infos[j].ID })
	return infos
}

// untestedNotice tells a person that the source that just ran has never run
// against a real account, and how to send feedback. A source tested live gets
// no notice.
func untestedNotice(w io.Writer, info connector.Info) {
	if info.Tested.Live() {
		return
	}
	fmt.Fprintf(w, "%s: %s. Tell us how it went: trustabl-discover feedback %s\n", info.ID, connector.UntestedLabel, info.ID)
}
