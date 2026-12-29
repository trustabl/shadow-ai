package awsread

import "time"

// SetThrottleBackoff shortens the first wait before a throttled request is
// sent again, and returns the function that puts it back.
func SetThrottleBackoff(d time.Duration) (restore func()) {
	old := throttleBackoff
	throttleBackoff = d
	return func() { throttleBackoff = old }
}

// SetTaskRoleHost stands in for the address where ECS gives a task its role,
// and returns the function that puts it back.
func SetTaskRoleHost(host string) (restore func()) {
	old := taskRoleHost
	taskRoleHost = host
	return func() { taskRoleHost = old }
}

// TaskOrPodGivesRoles is givesRoles for a task and a pod.
func TaskOrPodGivesRoles(address string) bool { return givesRoles(address, roleHosts) }

// InstanceGivesRoles is givesRoles for an instance.
func InstanceGivesRoles(address string) bool { return givesRoles(address, instanceHosts) }

// SetRoleTimeout shortens the wait for the address that gives a role, and
// returns the function that puts it back.
func SetRoleTimeout(d time.Duration) (restore func()) {
	old := roleTimeout
	roleTimeout = d
	return func() { roleTimeout = old }
}
