package detect

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// TestMain runs the helper program modes when DETECT_HELPER is set. Tests
// copy the test binary under a plain name and run it as a program.
func TestMain(m *testing.M) {
	switch os.Getenv("DETECT_HELPER") {
	case "":
		keyring.MockInit()
		os.Exit(m.Run())
	case "print":
		fmt.Print("hello\n")
	case "folder":
		wd, _ := os.Getwd()
		fmt.Print(wd)
	case "fail":
		s := os.Getenv("DETECT_HELPER_SECRET")
		fmt.Fprint(os.Stdout, s)
		fmt.Fprint(os.Stderr, s)
		os.Exit(3)
	case "sleep":
		time.Sleep(30 * time.Second)
	case "flood":
		buf := make([]byte, 64<<10)
		for i := 0; i < 32; i++ {
			if _, err := os.Stdout.Write(buf); err != nil {
				os.Exit(4)
			}
		}
	}
	os.Exit(0)
}
