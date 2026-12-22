#!/bin/sh
# A mounted repo often belongs to another user id than the container's, and git
# then refuses to read it. Trustabl Discover leaves out the git config of the
# user and the system, so the setting that allows it has to be on the command
# line. This file is first on the PATH.
#
# A repo's own config can also name a remote that starts a program, and git
# would run it to get an object the repo lacks. So git may use no protocol
# unless the caller names one, as an organization scan does to clone.
export GIT_ALLOW_PROTOCOL="${GIT_ALLOW_PROTOCOL-}"
exec /usr/bin/git -c safe.directory='*' "$@"
