package entra

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/idkit"
	"github.com/trustabl/shadow-ai/internal/azurecloud"
)

// FindCredential looks for a Microsoft Graph credential in the variables of the
// families given (a family is a variable prefix such as TRUSTABL_ENTRA_), then
// in Azure's own variables, then in the Azure CLI's session. The Microsoft 365
// connector shares it. Each family P is tried as P+TENANT_ID with P+CLIENT_ID
// and P+CLIENT_SECRET (a client secret), else with P+ACCESS_TOKEN (an access
// token). Azure's own are AZURE_TENANT_ID, AZURE_CLIENT_ID and
// AZURE_CLIENT_SECRET, and the session is what az account get-access-token
// prints. A login that Azure's own variables or the CLI hold for another cloud
// than Microsoft's public one is not taken, and the Availability holds a note
// that says so.
//
// Every value is checked against the Spec as a person's would be, and a
// credential is returned only whole and with its tenant. From names the variable
// or the command, never a value. Nothing found gives an empty Availability.
// When env has a client, a credential found is tried with Microsoft: a token,
// then a read of the organization. Accepted, or refused only a permission, it is
// validated. Refused, the Availability comes back with a credential_refused
// problem.
func FindCredential(ctx context.Context, env connector.Env, families ...string) (connector.Availability, error) {
	info := (&Connector{}).Info()
	av, ok := fromVariables(ctx, env, info, families)
	if note := av.Note; !ok {
		if av, ok = fromAzureCLI(ctx, env, info); !ok && note != "" {
			av.Note = note
		}
	}
	if !ok {
		return av, nil
	}
	if env.Client == nil {
		return av, nil
	}
	return idkit.Validate(env, av, whoami(ctx, env, av))
}

// fromVariables tries each family, then Azure's own variables. When it finds
// nothing, the Availability holds at most the note on a login that is not taken.
func fromVariables(ctx context.Context, env connector.Env, info connector.Info, families []string) (connector.Availability, bool) {
	secretFields := idkit.FormFields(info, "client_secret")
	tokenFields := idkit.FormFields(info, "access_token")
	try := func(tenantVar, clientVar, secretVar, tokenVar string) (connector.Availability, bool) {
		tenant, _ := idkit.Lookup(env, idkit.Var{Name: tenantVar})
		settings := idkit.Checked(info.Spec.Settings, map[string]string{"tenant_id": strings.ToLower(tenant)})
		if settings["tenant_id"] == "" {
			return connector.Availability{}, false
		}
		if secretVar != "" {
			client, _ := idkit.Lookup(env, idkit.Var{Name: clientVar})
			secret, from := idkit.Lookup(env, idkit.Var{Name: secretVar})
			withClient := idkit.Checked(info.Spec.Settings, map[string]string{"tenant_id": settings["tenant_id"], "client_id": client})
			cred := idkit.Checked(secretFields, map[string]string{"client_secret": secret})
			if idkit.Complete(secretFields, cred) && withClient["client_id"] != "" {
				return idkit.Found(withClient, cred, from), true
			}
		}
		if tokenVar != "" {
			token, from := idkit.Lookup(env, idkit.Var{Name: tokenVar})
			cred := idkit.Checked(tokenFields, map[string]string{"access_token": token})
			if idkit.Complete(tokenFields, cred) {
				return idkit.Found(settings, cred, from), true
			}
		}
		return connector.Availability{}, false
	}
	for _, p := range families {
		if av, ok := try(p+"TENANT_ID", p+"CLIENT_ID", p+"CLIENT_SECRET", p+"ACCESS_TOKEN"); ok {
			return av, true
		}
	}
	av, ok := try("AZURE_TENANT_ID", "AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET", "")
	if ok {
		if note := azurecloud.Variables(ctx, env, av.From); note != "" {
			return connector.Availability{Note: note}, false
		}
	}
	return av, ok
}

// fromAzureCLI reads the Azure CLI's Graph token and its tenant. A command that
// fails or prints something else finds nothing. When it finds nothing, the
// Availability holds at most the note on a login that is not taken.
func fromAzureCLI(ctx context.Context, env connector.Env, info connector.Info) (connector.Availability, bool) {
	raw, err := env.Command(ctx, "az", "account", "get-access-token", "--resource-type", "ms-graph", "--output", "json")
	if err != nil {
		return connector.Availability{}, false
	}
	var out struct {
		AccessToken string `json:"accessToken"`
		Tenant      string `json:"tenant"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return connector.Availability{}, false
	}
	settings := idkit.Checked(info.Spec.Settings, map[string]string{"tenant_id": strings.ToLower(strings.TrimSpace(out.Tenant))})
	fields := idkit.FormFields(info, "access_token")
	cred := idkit.Checked(fields, map[string]string{"access_token": strings.TrimSpace(out.AccessToken)})
	if settings["tenant_id"] == "" || !idkit.Complete(fields, cred) {
		return connector.Availability{}, false
	}
	if note := azurecloud.CLI(ctx, env); note != "" {
		return connector.Availability{Note: note}, false
	}
	return idkit.Found(settings, cred, "az account get-access-token"), true
}

// whoami checks a credential found with Microsoft: a Graph token, then one read
// of the organization. Nothing it answers is kept or logged.
func whoami(ctx context.Context, env connector.Env, av connector.Availability) error {
	in := connector.Input{Settings: av.Settings, Credential: av.Credential, Client: env.Client, Log: env.Log}
	graph := GraphBase(in)
	if graph == "" {
		return connector.Problemf(connector.CodeProviderError, "the Microsoft Graph address is not usable")
	}
	token, err := GraphToken(ctx, in)
	if err != nil {
		return err
	}
	var body struct {
		Value []struct{} `json:"value"`
	}
	_, err = env.Client.GetJSON(ctx, connector.Request{
		URL: graph + "/organization?$select=id", Template: "/organization", API: apiGraph,
		Header: http.Header{"Authorization": {"Bearer " + token}},
	}, &body)
	return err
}
