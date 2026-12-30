//go:build windows

package winreg

import (
	"errors"
	"testing"
)

func TestOpenReal(t *testing.T) {
	r := Open()
	vals, err := r.Values(HKLM, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, "CurrentBuild")
	if err != nil || vals["CurrentBuild"] == "" {
		t.Fatalf("CurrentBuild: %v err %v", vals, err)
	}
	subs, err := r.SubKeys(HKLM, "SOFTWARE")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range subs {
		if s == "Microsoft" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Microsoft not in %v", subs)
	}
	if _, err := r.SubKeys(HKLM, `SOFTWARE\No Such Key Here`); err != ErrNotExist {
		t.Fatalf("want ErrNotExist, got %v", err)
	}
}

// Every Windows has more than two keys under SOFTWARE and a build number
// longer than one character, so small limits show what a huge key does.
func TestReal_Limits(t *testing.T) {
	const version = `SOFTWARE\Microsoft\Windows NT\CurrentVersion`
	small := real{maxSubKeys: 2, maxValue: 4}
	if got, err := small.SubKeys(HKLM, "SOFTWARE"); !errors.Is(err, ErrCap) || got != nil {
		t.Errorf("SubKeys: %v err %v", got, err)
	}
	if got, err := small.Values(HKLM, version, "CurrentBuild"); !errors.Is(err, ErrCap) || got != nil {
		t.Errorf("Values: %v err %v", got, err)
	}
	if got, err := small.Values(HKLM, version, "No Such Value"); err != nil || len(got) != 0 {
		t.Errorf("a missing value: %v err %v", got, err)
	}
}
