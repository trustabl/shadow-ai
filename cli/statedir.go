package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/state"
)

// stateFolder is the state folder named by --state-dir, or the default one. It
// is the folder the files are really in, which on Windows can be another one.
func stateFolder(cmd *cobra.Command, d deps) (string, error) {
	dir, err := cmd.Flags().GetString("state-dir")
	if err == nil && dir == "" {
		dir, err = d.stateDir()
	}
	if err != nil {
		return "", err
	}
	resolved, err := state.ResolveDir(dir)
	if errors.Is(err, state.ErrPackaged) {
		return "", packagedError(dir)
	}
	return resolved, err
}

// packagedError says what to do when an app's own copy of AppData is in the way.
func packagedError(dir string) error {
	return fmt.Errorf("the state folder %s cannot be used from inside this app. Windows gives the app "+
		"its own copy of AppData, and going on could lose what an earlier run saved. "+
		"Pass --state-dir with a folder outside AppData, and the same one each time", dir)
}

// lockedError says what to do when another run has the state folder.
func lockedError(dir string) error {
	return fmt.Errorf("another run is using the state folder %s. Wait for it to end, or pass --state-dir with another folder", dir)
}

// openState opens the state folder named by --state-dir, or the default one,
// and takes its lock. The caller closes it.
func openState(cmd *cobra.Command, d deps) (*state.State, error) {
	dir, err := stateFolder(cmd, d)
	if err != nil {
		return nil, err
	}
	st, err := state.Open(dir)
	return st, stateError(err, dir)
}

// stateError says what to do about a state folder that could not be opened.
func stateError(err error, dir string) error {
	switch {
	case errors.Is(err, state.ErrLocked):
		return lockedError(dir)
	case errors.Is(err, state.ErrPackaged):
		return packagedError(dir)
	}
	return err
}
