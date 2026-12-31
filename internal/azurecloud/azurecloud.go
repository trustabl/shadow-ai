// Package azurecloud tells whether a login that Azure's own tools share is one for
// Microsoft's public cloud. The US government and the China cloud have their own sign-in
// servers and their own Microsoft Graph, and Discover reads only those of the public one.
// So a login that is for another cloud is not taken: it would be sent to a server it is
// not for.
package azurecloud

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
)

// public is what the Azure CLI calls the public cloud.
const public = "AzureCloud"

const onlyPublic = "another cloud than Microsoft's public one, the only one Discover reads"

var (
	// signIn are the sign-in servers of the public cloud.
	signIn = []string{"login.microsoftonline.com", "login.microsoft.com", "login.windows.net", "sts.windows.net"}
	// others are the names that Azure's older SDKs take for the other clouds.
	others = []string{"azurechinacloud", "azuregermancloud", "azureusgovernment", "azureusgovernmentcloud"}
)

// Variables is the note on the login in Azure's own variables, of which from holds the
// secret, when that login is for another cloud, or "". AZURE_AUTHORITY_HOST holds the
// sign-in server that Azure's SDKs use, and AZURE_ENVIRONMENT the name of the cloud for
// older ones.
func Variables(env connector.Env, from string) string {
	elsewhere := ""
	host, _ := env.Getenv("AZURE_AUTHORITY_HOST")
	name, _ := env.Getenv("AZURE_ENVIRONMENT")
	switch host = strings.TrimSpace(host); {
	case host != "" && !slices.Contains(signIn, hostOf(host)):
		elsewhere = "AZURE_AUTHORITY_HOST"
	case slices.Contains(others, strings.ToLower(strings.TrimSpace(name))):
		elsewhere = "AZURE_ENVIRONMENT"
	default:
		return ""
	}
	return "the login in " + from + " is not used, since " + elsewhere + " names " + onlyPublic
}

// CLI is the note on a token that the Azure CLI gave, when the CLI is set up for another
// cloud, or "". One that does not say which cloud it is set up for may be for another.
func CLI(ctx context.Context, env connector.Env) string {
	const unused = "the login of the Azure CLI is not used, since "
	out, err := env.Command(ctx, "az", "cloud", "show", "--query", "name", "--output", "tsv")
	switch name := strings.TrimSpace(string(out)); {
	case err != nil || name == "":
		return unused + "the CLI does not say which cloud it is for"
	case name != public:
		return unused + "the CLI is set up for " + onlyPublic
	}
	return ""
}

// hostOf is the lowercase host of an address, with or without a scheme, or "".
func hostOf(address string) string {
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
