package cli

import (
	"errors"
	"io/fs"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/detect"
)

// rolesOnlyFile is a file the Docker image keeps beside this program. With it
// there, the sources that read AWS do it with an IAM role only: AWS
// Marketplace takes no container that asks for AWS credentials.
//
// It is a file, not a variable, so a person who runs the image cannot turn it
// off. It belongs to root, the image runs as another user, and a mount over
// its folder hides this program too. The path is fixed, so a copy of the
// program anywhere in the image follows the same rule.
const rolesOnlyFile = "/usr/local/bin/trustabl-discover.aws-roles-only"

// awsRolesOnly is true in the Docker image. Only a file that is surely not
// there means this is not the image.
func awsRolesOnly(goos string, lstat func(string) (fs.FileInfo, error)) bool {
	if goos != "linux" {
		return false
	}
	_, err := lstat(rolesOnlyFile)
	return !errors.Is(err, fs.ErrNotExist)
}

// builtIn is every source built into this program. With rolesOnly, those that
// read AWS take no key.
func builtIn(rolesOnly bool) (*connector.Registry, error) {
	if rolesOnly {
		return all.RolesOnlyRegistry()
	}
	return all.Registry()
}

// roleSetup says how to set up a source that takes no credential and reads as
// an identity its connector finds by itself (connector.Spec.Ambient), as the
// AWS sources do in the image. It is empty for any other source.
func roleSetup(info connector.Info) string {
	if info.Spec.Ambient == "" || len(info.Spec.Credentials) > 0 {
		return ""
	}
	return ambientSetup(info)
}

// settingsSetup says how to set up a source that takes no credential and reads as
// nobody: only its variables do, since connect stores a credential. It is empty
// for any other source, and for one that needs no setting.
func settingsSetup(info connector.Info) string {
	vars := detect.RequiredVars(info.ID, info.Spec)
	if len(info.Spec.Credentials) > 0 || info.Spec.Ambient != "" || vars == "" {
		return ""
	}
	return "Set " + vars + "."
}

// ambientSetup names the identity a source finds by itself, and the variables
// of the settings it needs beside it.
func ambientSetup(info connector.Info) string {
	return "It reads with the " + info.Spec.Ambient + ": set " + detect.RequiredVars(info.ID, info.Spec) + "."
}
