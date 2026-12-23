package awsread

import "time"

// SetThrottleBackoff shortens the first wait before a throttled request is
// sent again, and returns the function that puts it back.
func SetThrottleBackoff(d time.Duration) (restore func()) {
	old := throttleBackoff
	throttleBackoff = d
	return func() { throttleBackoff = old }
}

// SetRoleTimeout shortens the wait for the address that gives a role, and
// returns the function that puts it back.
func SetRoleTimeout(d time.Duration) (restore func()) {
	old := roleTimeout
	roleTimeout = d
	return func() { roleTimeout = old }
}
