package endpoint

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
)

func hexSum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestDeviceName(t *testing.T) {
	if n, err := DeviceName("Dev-0142"); err != nil || n != "dev-0142" {
		t.Errorf("got %q, %v", n, err)
	}
	if _, err := DeviceName("bad name!"); err == nil {
		t.Error("want an error")
	}
}

func TestReadMachine_Linux(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"etc/os-release":                  "NAME=\"Ubuntu\"\nVERSION_ID=\"24.04\"\n",
		"sys/class/dmi/id/product_serial": "SN-0142\n",
		"sys/class/dmi/id/product_uuid":   "4C4C4544-0000-1000-8000-B7C04F4D4C33\n",
	})
	m, err := readMachine(newTestScanner(t, env), "dev-0142")
	if err != nil {
		t.Fatal(err)
	}
	if m.OSVersion != "24.04" || m.EvidencePath != "/etc/os-release" || m.OS != "linux" {
		t.Errorf("machine %+v", m)
	}
	if m.SerialKey != "device-serial:"+hexSum("SN-0142") {
		t.Errorf("serial key %q", m.SerialKey)
	}
	if m.UUIDKey != "device-uuid:"+hexSum(strings.ToLower("4C4C4544-0000-1000-8000-B7C04F4D4C33")) {
		t.Errorf("uuid key %q", m.UUIDKey)
	}
}

func TestReadMachine_JunkIDs(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"etc/os-release":                  "VERSION_ID=24.04\n",
		"sys/class/dmi/id/product_serial": "To be filled by O.E.M.\n",
		"sys/class/dmi/id/product_uuid":   "FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF\n",
	})
	m, err := readMachine(newTestScanner(t, env), "dev-0142")
	if err != nil {
		t.Fatal(err)
	}
	if m.SerialKey != "" || m.UUIDKey != "" {
		t.Errorf("keys %q %q", m.SerialKey, m.UUIDKey)
	}
}

func TestReadMachine_Darwin(t *testing.T) {
	env, root := testEnv(t, "darwin")
	writeTree(t, root, map[string]string{
		"System/Library/CoreServices/SystemVersion.plist": `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>ProductVersion</key><string>15.1</string></dict></plist>`,
	})
	m, err := readMachine(newTestScanner(t, env), "dev-0142")
	if err != nil {
		t.Fatal(err)
	}
	if m.OSVersion != "15.1" || m.SerialKey != "" || m.UUIDKey != "" ||
		m.EvidencePath != "/System/Library/CoreServices/SystemVersion.plist" {
		t.Errorf("machine %+v", m)
	}
	// The key of TestDeviceKeys, which a Fleet server's list gives too.
	const key = "device-uuid:da64b0898de3cfd2c7d08e7cdfdd073f8aaf7ad6926587dc0d6c75b35839f10b"
	for _, c := range []struct {
		id   [16]byte
		err  error
		want string
	}{
		{[16]byte{0x4C, 0x4C, 0x45, 0x44, 0x00, 0x35, 0x4B, 0x10, 0x80, 0x44, 0xB2, 0xC0, 0x4F, 0x4E, 0x4D, 0x32}, nil, key},
		{[16]byte{}, nil, ""},
		{[16]byte{}, errors.New("not permitted"), ""},
	} {
		env.Firmware = func() (string, string, error) {
			if c.err != nil {
				return "", "", c.err
			}
			return "", formatUUID(c.id), nil
		}
		m, err := readMachine(newTestScanner(t, env), "dev-0142")
		if err != nil || m.UUIDKey != c.want || m.SerialKey != "" {
			t.Errorf("id %x: machine %+v, %v", c.id, m, err)
		}
	}
}

func TestReadMachine_Windows(t *testing.T) {
	env, _ := testEnv(t, "windows")
	reg, err := winreg.LoadFake([]byte(`{"HKLM\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion": {"CurrentBuild": "26100"}}`))
	if err != nil {
		t.Fatal(err)
	}
	env.Registry = reg
	env.Firmware = func() (string, string, error) { return "sn-0142", "4C4C4544-0000-1000-8000-B7C04F4D4C33", nil }
	m, err := readMachine(newTestScanner(t, env), "dev-0142")
	if err != nil {
		t.Fatal(err)
	}
	if m.OSVersion != "26100" || m.EvidencePath != "C:/Windows/System32/config/SOFTWARE" {
		t.Errorf("machine %+v", m)
	}
	if m.SerialKey != "device-serial:"+hexSum("SN-0142") || !strings.HasPrefix(m.UUIDKey, "device-uuid:") {
		t.Errorf("keys %q %q", m.SerialKey, m.UUIDKey)
	}
}

func TestDeviceKeys(t *testing.T) {
	// The vectors correlation uses, so every connector spells keys the same.
	s := newTestScanner(t, Env{OS: "linux"})
	if got := s.hashSerial(" C02ABC123XYZ\n"); got != "device-serial:fbf6bd81298995a363f1418b2941bb4c995696c93f3a27e2cb83d7703b030927" {
		t.Errorf("serial key %q", got)
	}
	if got := s.hashUUID("4C4C4544-0035-4B10-8044-B2C04F4E4D32"); got != "device-uuid:da64b0898de3cfd2c7d08e7cdfdd073f8aaf7ad6926587dc0d6c75b35839f10b" {
		t.Errorf("uuid key %q", got)
	}
	if got := s.hashSerial("  "); got != "" {
		t.Errorf("blank serial gave %q", got)
	}
	if got := s.hashUUID("  "); got != "" {
		t.Errorf("blank uuid gave %q", got)
	}
}
