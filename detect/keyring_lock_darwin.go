//go:build darwin

package detect

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// interactionNotAllowed is how /usr/bin/security ends when macOS would have to ask the
// person at the screen, and cannot.
const interactionNotAllowed = 36

// keychainLocked asks for the settings of the login keychain, which macOS gives only
// while the keychain is open. In a session at the screen macOS would ask the person to
// open it, so this looks only in the others, such as one over SSH.
func keychainLocked() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	run := func(program, arg string) (string, error) {
		out, err := exec.CommandContext(ctx, program, arg).Output()
		return strings.TrimSpace(string(out)), err
	}
	if session, err := run("/bin/launchctl", "managername"); err != nil || session == "Aqua" {
		return false
	}
	_, err := run("/usr/bin/security", "show-keychain-info")
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == interactionNotAllowed
}
