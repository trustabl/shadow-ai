package fleet

import (
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/devicekit"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// host is one host in Fleet's host list, with the fields the connector reads.
type host struct {
	ID                uint64     `json:"id"`
	Hostname          string     `json:"hostname"`
	ComputerName      string     `json:"computer_name"`
	UUID              string     `json:"uuid"`
	HardwareSerial    string     `json:"hardware_serial"`
	Platform          string     `json:"platform"`
	OSVersion         string     `json:"os_version"`
	SeenTime          string     `json:"seen_time"`
	SoftwareUpdatedAt string     `json:"software_updated_at"`
	Software          []software `json:"software"`
}

// software is one row of a host's software inventory.
type software struct {
	Name           string   `json:"name"`
	Version        string   `json:"version"`
	Source         string   `json:"source"`
	Vendor         string   `json:"vendor"`
	ExtensionID    string   `json:"extension_id"`
	ExtensionFor   string   `json:"extension_for"`
	Browser        string   `json:"browser"`
	InstalledPaths []string `json:"installed_paths"`
}

// mapped is what one host gives.
type mapped struct {
	Observations []schema.Observation
	// LeftOut counts evidence values the schema refused and the mapping dropped.
	LeftOut int
	// Apps are the apps on it that people sign in to.
	Apps []connector.App
	// Nameless is how many agents and apps are on a host with no usable name, which is
	// left out.
	Nameless int
	// NoSoftware is true when the host listed no software rows.
	NoSoftware bool
	// Read is 1 for the host, 1 for each software row and 1 for an inventory
	// that holds rows.
	Read int
}

// confidenceDevice is how sure a Fleet host record makes the device.
const confidenceDevice = 90

// mapHost turns one host into a device observation and an agent observation
// for each product its software matches.
func mapHost(h host, b *signatures.Bundle, now time.Time) mapped {
	var m mapped
	m.Read = 1 + len(h.Software)
	if len(h.Software) > 0 {
		m.Read++
	} else {
		m.NoSoftware = true
	}
	name, ok := devicekit.Name(h.Hostname, h.ComputerName)
	if !ok {
		on := map[string]bool{}
		for _, s := range h.Software {
			if match, ok := productOf(s, h.Platform, b); ok {
				on[match.Product.ID] = true
			}
		}
		m.Nameless = len(on)
		return m
	}
	keys := deviceKeys(h, name, b)
	source := "device:" + name

	attrs := schema.Attributes{"device": name}
	if os := osOf(h.Platform); os != "" {
		attrs["os"] = os
	}
	if v := devicekit.OSVersion(h.OSVersion); v != "" {
		attrs["os_version"] = v
	}
	attrs["managed_by"] = "fleet"
	record := schema.Evidence{"kind": "api_record", "provider": apiName, "endpoint": hostsPath}
	if h.ID != 0 {
		record["record_id"] = strconv.FormatUint(h.ID, 10)
	}
	m.Observations = append(m.Observations, schema.Observation{
		Kind:       schema.KindDevice,
		Source:     source,
		ObservedAt: devicekit.ObservedAt(now, h.SeenTime),
		Confidence: confidenceDevice,
		Evidence:   record,
		Role:       schema.RoleFound,
		Keys:       slices.Clone(keys),
		Attributes: attrs,
	})

	seenAt := devicekit.ObservedAt(now, h.SoftwareUpdatedAt, h.SeenTime)
	var agents []schema.Observation
	for _, s := range h.Software {
		match, ok := productOf(s, h.Platform, b)
		if !ok {
			continue
		}
		if match.Product.Kind != "agent" {
			if app := (connector.App{Product: match.Product.ID, Device: name}); !slices.Contains(m.Apps, app) {
				m.Apps = append(m.Apps, app)
			}
			continue
		}
		ev, left := evidenceOf(s, match)
		m.LeftOut += left
		agents = append(agents, schema.Observation{
			Kind:        schema.KindAgent,
			Source:      source,
			ObservedAt:  seenAt,
			Layer:       match.Product.Layer,
			AgentType:   match.Product.AgentType,
			Name:        match.Product.Name,
			Fingerprint: "process:" + match.Product.ID,
			Confidence:  match.Product.Confidence,
			Evidence:    ev,
			Role:        schema.RoleFound,
			Keys:        slices.Clone(keys),
		})
	}
	m.Observations = append(m.Observations, devicekit.Dedupe(agents)...)
	return m
}

// productOf is the product in the signatures that a row of software is.
func productOf(s software, platform string, b *signatures.Bundle) (signatures.Match, bool) {
	row, ok := rowOf(s, osOf(platform))
	if !ok {
		return signatures.Match{}, false
	}
	match, ok := b.Match(row)
	return match, ok && match.Product != nil
}

// deviceKeys are the keys of a host, sorted. A serial or UUID that is blank or
// a placeholder is left out.
func deviceKeys(h host, name string, b *signatures.Bundle) []string {
	mdm := ""
	if h.ID != 0 {
		mdm = "device-mdm:fleet:" + strconv.FormatUint(h.ID, 10)
	}
	return devicekit.Keys("device-name:"+name, devicekit.SerialKey(b, h.HardwareSerial), devicekit.UUIDKey(b, h.UUID), mdm)
}

// linuxPlatforms are the platforms Fleet reports for Linux hosts.
var linuxPlatforms = map[string]bool{
	"ubuntu": true, "debian": true, "rhel": true, "centos": true, "fedora": true,
	"amzn": true, "sles": true, "opensuse-leap": true, "opensuse-tumbleweed": true,
	"arch": true, "archarm": true, "manjaro": true, "kali": true, "gentoo": true,
	"pop": true, "linuxmint": true, "nixos": true, "endeavouros": true, "void": true,
	"tuxedo": true, "neon": true, "rocky": true, "almalinux": true,
}

// osOf is darwin, windows or linux for a Fleet platform, or "" for any other.
func osOf(platform string) string {
	p := strings.ToLower(strings.TrimSpace(platform))
	switch {
	case p == "darwin", p == "windows", p == "linux":
		return p
	case linuxPlatforms[p]:
		return "linux"
	}
	return ""
}

// linuxPython is the prefix Fleet puts on every Python package of a Linux
// host, after lowercasing the name: aider-chat is stored as
// python3-aider-chat, and a package named python3-openid as
// python3-python3-openid. macOS and Windows hosts keep the package's own name.
// Seen on Fleet 5.0.0.
const linuxPython = "python3-"

// rowOf is the signatures row for a software row, by Fleet's source. hostOS is
// the host's operating system, as osOf names it.
func rowOf(s software, hostOS string) (signatures.Row, bool) {
	row := signatures.Row{Name: s.Name, Version: s.Version}
	switch s.Source {
	case "apps":
		row.Kind = signatures.RowMacApp
		row.Name = appName(s)
	case "programs":
		row.Kind = signatures.RowWinApp
		row.Publisher = s.Vendor
	case "deb_packages", "rpm_packages":
		row.Kind = signatures.RowPackage
	case "homebrew_packages":
		row.Kind = signatures.RowBrew
	case "npm_packages":
		row.Kind = signatures.RowNPM
	case "python_packages":
		row.Kind = signatures.RowPython
		if hostOS == "linux" {
			row.Name = strings.TrimPrefix(s.Name, linuxPython)
		}
	case "vscode_extensions":
		row.Kind = signatures.RowExtension
	case "jetbrains_plugins":
		row.Kind = signatures.RowJetBrains
	case "chrome_extensions", "firefox_addons":
		row.Kind = signatures.RowBrowser
		row.Name = s.ExtensionID
	case "go_binaries":
		row.Kind = signatures.RowProcess
		for _, p := range s.InstalledPaths {
			if p != "" {
				row.Path = localPath(p)
				break
			}
		}
	default:
		return signatures.Row{}, false
	}
	if row.Name == "" {
		return signatures.Row{}, false
	}
	return row, true
}

// appName is the name of a Mac app as the bundle writes it: the folder name of
// its first path ending .app, else its name with .app added.
func appName(s software) string {
	for _, p := range s.InstalledPaths {
		p = strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
		if strings.HasSuffix(strings.ToLower(p), ".app") {
			return path.Base(p)
		}
	}
	if s.Name == "" || strings.HasSuffix(strings.ToLower(s.Name), ".app") {
		return s.Name
	}
	return s.Name + ".app"
}

// homeFolder finds the leftmost home folder the schema refuses to see written
// out.
var homeFolder = regexp.MustCompile(`(?i)(?:^|/)(?:users|home)/[^/]+|^/root(?:/|$)`)

// localPath is a path as the report takes it: slashes forward, none at the
// end, and the home folder, behind any mount, written as ~.
func localPath(p string) string {
	p = strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
	loc := homeFolder.FindStringIndex(p)
	if loc == nil {
		return p
	}
	home := strings.TrimRight(p[:loc[1]], "/")
	return signatures.NormalizePath(p, home)
}

// evidenceOf is the evidence of a software row that matched a product, and how
// many values it left out. A value the schema refuses is dropped; when the
// value the evidence is about is refused, the evidence names the product.
func evidenceOf(s software, m signatures.Match) (schema.Evidence, int) {
	left := 0
	version := s.Version
	if version == "" {
		version = m.Version
	}
	var kind, field, subject string
	switch s.Source {
	case "npm_packages":
		kind, field, subject = "npm_package", "package", s.Name
	case "python_packages":
		kind, field, subject = "python_package", "package", s.Name
	case "vscode_extensions":
		kind, field, subject = "ide_extension", "extension", s.Name
	case "chrome_extensions", "firefox_addons":
		// Some Firefox ids are a GUID in braces. The report writes it without
		// them, as the machine scan does.
		kind, field, subject = "browser_extension", "extension", strings.Trim(s.ExtensionID, "{}")
	default:
		kind, field, subject = "installed_app", "app", s.Name
	}

	// optional adds a field the schema takes, or counts it as left out.
	ev := schema.Evidence{"kind": kind}
	optional := func(k, f, v string) {
		if v == "" {
			return
		}
		if schema.KeepEvidenceValue(k, f, v) {
			ev[f] = v
		} else {
			left++
		}
	}

	if !schema.KeepEvidenceValue(kind, field, subject) {
		// The required value is refused, so the evidence says only which product.
		ev = schema.Evidence{"kind": "installed_app", "app": m.Product.Name}
		left = 1
		kind = "installed_app"
		optional(kind, "version", version)
		return ev, left
	}
	ev[field] = subject
	optional(kind, "version", version)

	switch kind {
	case "ide_extension":
		// The id is publisher.name. An id with no dot names no publisher.
		if pub, _, ok := strings.Cut(s.Name, "."); ok {
			optional(kind, "publisher", pub)
		}
		optional(kind, "ide", s.ExtensionFor)
	case "browser_extension":
		browser := s.ExtensionFor
		if browser == "" {
			browser = s.Browser
		}
		if browser == "" && s.Source == "firefox_addons" {
			browser = "firefox"
		}
		optional(kind, "browser", browser)
	case "installed_app":
		optional(kind, "publisher", s.Vendor)
		left += addPath(ev, kind, s.InstalledPaths)
	default:
		left += addPath(ev, kind, s.InstalledPaths)
	}
	return ev, left
}

// addPath puts the first path the schema takes on ev, in sorted order. It
// returns 1 when there were paths and none was taken.
func addPath(ev schema.Evidence, kind string, paths []string) int {
	var ok []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		ok = append(ok, localPath(p))
	}
	if len(ok) == 0 {
		return 0
	}
	sort.Strings(ok)
	for _, p := range ok {
		if schema.KeepEvidenceValue(kind, "path", p) {
			ev["path"] = p
			return 0
		}
	}
	return 1
}
