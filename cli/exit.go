package cli

// Exit codes the commands add to ExitOK and ExitError.
const (
	// ExitNoMachine means no home on the machine could be read.
	ExitNoMachine = 3
	// ExitPartial means a report was printed but some of the machine was not
	// read in full. For connections, it means that a credential does not work.
	ExitPartial = 5
	// ExitPushFailed means sending the report to the Console failed.
	ExitPushFailed = 6
)

// exitError carries an exit code out of a command. A message that is empty
// prints nothing.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }
