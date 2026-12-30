//go:build windows

package endpoint

import (
	"testing"

	"golang.org/x/sys/windows"
)

// TestHeldByAdmins judges security descriptors as Windows writes them. BA, SY
// and BU are the Administrators, SYSTEM and the Users group.
func TestHeldByAdmins(t *testing.T) {
	const (
		dana = "S-1-5-21-1-2-3-1001"
		both = "(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
		// What C:\ProgramData hands down: everybody may read, and add files.
		below = both + "(A;OICIIO;GA;;;CO)(A;OICI;0x1200a9;;;BU)(A;CI;DCLCRPCR;;;BU)"
	)
	for _, c := range []struct {
		name, sddl  string
		file, above bool // held as the file itself, and as a folder above it
	}{
		{"a folder as ProgramData makes it", "O:BAD:" + below, false, true},
		{"a file an administrator put there", "O:BAD:" + both + "(A;ID;0x1200a9;;;BU)", true, true},
		{"a file a person put there", "O:" + dana + "D:" + both + "(A;ID;FA;;;" + dana + ")", false, false},
		{"a person's, with no right of their own", "O:" + dana + "D:" + both, false, false},
		{"everybody may write", "O:SYD:" + both + "(A;;0x1301bf;;;BU)", false, false},
		{"everybody may delete what is in it", "O:SYD:" + both + "(A;;0x40;;;WD)", false, false},
		{"everybody may change the rights", "O:SYD:" + both + "(A;;WD;;;AU)", false, false},
		{"everybody may do all, in general terms", "O:SYD:" + both + "(A;;GA;;;BU)", false, false},
		{"a right that is refused", "O:SYD:(D;;FA;;;BU)" + both, true, true},
		{"a right for new files only", "O:SYD:" + both + "(A;OICIIO;FA;;;BU)", true, true},
		{"the installer of Windows", "O:S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464D:" + both, true, true},
		{"the administrators of a domain", "O:S-1-5-21-1-2-3-512D:" + both + "(A;;FA;;;S-1-5-21-1-2-3-519)(A;;FA;;;S-1-3-4)", true, true},
		{"another group of a domain", "O:SYD:" + both + "(A;;FA;;;S-1-5-21-1-2-3-513)", false, false},
		{"an entry with a condition", `O:SYD:` + both + `(XA;;FA;;;BU;(@User.Title=="x"))`, false, false},
		{"no list", "O:SY", false, false},
		{"no owner", "D:" + both, false, false},
	} {
		sd, err := windows.SecurityDescriptorFromString(c.sddl)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := heldByAdmins(sd, change); got != c.file {
			t.Errorf("%s, the file itself: %v", c.name, got)
		}
		if got := heldByAdmins(sd, takeOver); got != c.above {
			t.Errorf("%s, a folder above: %v", c.name, got)
		}
	}
}
