package endpoint

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/plist"
	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
)

// Machine is what identifies the device.
type Machine struct {
	Name, OS, OSVersion, SerialKey, UUIDKey, EvidencePath string
}

var deviceNameShape = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,252}$`)

// DeviceName lower-cases a host name and checks it fits a device name.
func DeviceName(hostname string) (string, error) {
	n := strings.ToLower(strings.TrimSpace(hostname))
	if !deviceNameShape.MatchString(n) {
		return "", errors.New("host name is not a valid device name")
	}
	return n, nil
}

const (
	linuxOSRelease = "/etc/os-release"
	darwinVersion  = "/System/Library/CoreServices/SystemVersion.plist"
	winEvidence    = "/Windows/System32/config/SOFTWARE"
	winVersionKey  = `SOFTWARE\Microsoft\Windows NT\CurrentVersion`
	dmiSerial      = "/sys/class/dmi/id/product_serial"
	dmiUUID        = "/sys/class/dmi/id/product_uuid"
)

// readMachine gathers the device name, OS version and hashed hardware ids.
func readMachine(s *scanner, name string) (Machine, error) {
	m := Machine{Name: name, OS: s.env.OS}
	var serial, uuid string
	switch s.env.OS {
	case "linux":
		m.EvidencePath = linuxOSRelease
		if data, err := s.fs.ReadFile(linuxOSRelease, "config"); err == nil {
			m.OSVersion = osReleaseValue(data, "VERSION_ID")
		}
		serial, uuid = sysfsValue(s, dmiSerial), sysfsValue(s, dmiUUID)
	case "darwin":
		m.EvidencePath = darwinVersion
		if data, err := s.fs.ReadFile(darwinVersion, "config"); err == nil {
			if v, err := plist.Parse(data); err == nil {
				if d, ok := v.(map[string]any); ok {
					m.OSVersion, _ = d["ProductVersion"].(string)
				}
			}
		}
	case "windows":
		m.EvidencePath = strings.TrimRight(s.env.SystemDrive, "/") + winEvidence
		if s.env.Registry != nil {
			if vals, err := s.env.Registry.Values(winreg.HKLM, winVersionKey, "CurrentBuild"); err == nil {
				m.OSVersion = vals["CurrentBuild"]
			}
		}
	default:
		return m, fmt.Errorf("unsupported OS %q", s.env.OS)
	}
	if s.env.Firmware != nil {
		serial, uuid, _ = s.env.Firmware()
	}
	m.OSVersion = strings.TrimSpace(m.OSVersion)
	if !validVersion(m.OSVersion) {
		m.OSVersion = ""
	}
	m.SerialKey = s.hashSerial(serial)
	m.UUIDKey = s.hashUUID(uuid)
	return m, nil
}

func osReleaseValue(data []byte, key string) string {
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.TrimSpace(k) != key {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		return v
	}
	return ""
}

// sysfsValue reads a small kernel file. A failed read is not a gap: a plain
// user may not read these, and that is normal.
func sysfsValue(s *scanner, p string) string {
	f, err := os.Open(s.fs.Real(p))
	if err != nil {
		return ""
	}
	defer f.Close()
	data, _ := io.ReadAll(io.LimitReader(f, 256))
	return string(bytes.TrimSpace(data))
}

// formatUUID writes an id of 16 bytes the way device lists do.
func formatUUID(id [16]byte) string {
	return fmt.Sprintf("%X-%X-%X-%X-%X", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

// sha256Hex is the lower-case hex SHA-256 of v.
func sha256Hex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// hashSerial is the device-serial key: the SHA-256 hex of the serial trimmed
// and upper-cased, or "" for an empty or junk value. Correlation spells the
// key the same way.
func (s *scanner) hashSerial(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || s.bundle.IsJunkDeviceValue(v) {
		return ""
	}
	return "device-serial:" + sha256Hex(strings.ToUpper(v))
}

// hashUUID is the device-uuid key: the SHA-256 hex of the UUID trimmed and
// lower-cased, or "" for an empty, junk or all-F value.
func (s *scanner) hashUUID(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" || s.bundle.IsJunkDeviceValue(v) {
		return ""
	}
	if strings.Trim(strings.ReplaceAll(v, "-", ""), "f") == "" {
		return ""
	}
	return "device-uuid:" + sha256Hex(v)
}
