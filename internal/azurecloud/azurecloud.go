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

// signIn are the sign-in servers of the public cloud.
var signIn = []string{"login.microsoftonline.com", "login.microsoft.com", "login.windows.net", "sts.windows.net"}

// Variables is the note on the login in Azure's own variables, of which from holds the
// secret, when that login may be for another cloud, or "". AZURE_AUTHORITY_HOST holds the
// sign-in server that Azure's SDKs use, AZURE_ENVIRONMENT the name of the cloud for older
// ones, and AZURE_CLOUD_NAME the name for the Azure CLI. When no variable holds a sign-in
// server, the CLI is asked too: it may be the only thing here that is set up for another
// cloud. A login that nothing says this about is one for the public cloud, as it is for
// the SDKs.
func Variables(ctx context.Context, env connector.Env, from string) string {
	get := func(name string) string {
		v, _ := env.Getenv(name)
		return strings.TrimSpace(v)
	}
	host, older, cli := get("AZURE_AUTHORITY_HOST"), strings.ToLower(get("AZURE_ENVIRONMENT")), get("AZURE_CLOUD_NAME")
	elsewhere := ""
	switch {
	case host != "" && !slices.Contains(signIn, hostOf(host)):
		elsewhere = "AZURE_AUTHORITY_HOST names "
	// Every cloud has a name that starts like this. Programs of a company use the same
	// variable for words such as production.
	case strings.HasPrefix(older, "azure") && older != "azurecloud" && older != "azurepubliccloud":
		elsewhere = "AZURE_ENVIRONMENT names "
	case cli != "" && !strings.EqualFold(cli, public):
		elsewhere = "AZURE_CLOUD_NAME names "
	case host == "":
		if name := cloudOfCLI(ctx, env); name != "" && name != public {
			elsewhere = "the Azure CLI is set up for "
		}
	}
	if elsewhere == "" {
		return ""
	}
	return "the login in " + from + " is not used, since " + elsewhere + onlyPublic
}

// CLI is the note on a token that the Azure CLI gave, when the CLI is set up for another
// cloud, or "". One that does not say which cloud it is set up for may be for another.
func CLI(ctx context.Context, env connector.Env) string {
	const unused = "the login of the Azure CLI is not used, since "
	switch cloudOfCLI(ctx, env) {
	case public:
		return ""
	case "":
		return unused + "the CLI does not say which cloud it is for"
	}
	return unused + "the CLI is set up for " + onlyPublic
}

// cloudOfCLI is the name of the cloud that the Azure CLI is set up for, or "" when it is
// not here or does not say.
func cloudOfCLI(ctx context.Context, env connector.Env) string {
	out, err := env.Command(ctx, "az", "cloud", "show", "--query", "name", "--output", "tsv")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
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
