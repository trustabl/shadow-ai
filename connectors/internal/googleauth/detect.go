package googleauth

import (
	"context"
	"path/filepath"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/idkit"
)

// Detect finds a service account key where Google's own tooling keeps one: the
// file GOOGLE_APPLICATION_CREDENTIALS names, else gcloud's application default
// credentials file. Each is used only when it is a service account key, so a
// person's own credentials file is passed over. No setting is returned, since
// the admin the key acts as is for the person to give.
//
// When env has a client, the key is checked by asking Google for a token for
// the service account itself, with the source's own scopes, and nothing the
// answer holds is kept.
func Detect(ctx context.Context, env connector.Env, scopes []string) (connector.Availability, error) {
	cred, from := findKey(env, Credentials()[0].Fields)
	if cred == nil {
		return connector.Availability{}, nil
	}
	av := idkit.Found(nil, cred, from)
	if env.Client == nil {
		return av, nil
	}
	return idkit.Validate(env, av, whoami(ctx, env.Client, cred[keyField], scopes))
}

// findKey returns the first service account key file in Google's own places, as
// a credential, and where it came from.
func findKey(env connector.Env, fields []connector.Field) (map[string]string, string) {
	if raw, from := idkit.Lookup(env, idkit.Var{Name: "GOOGLE_APPLICATION_CREDENTIALS", File: true}); raw != "" {
		if cred := usable(fields, raw); cred != nil {
			return cred, from
		}
	}
	if dir := gcloudDir(env); dir != "" {
		if raw, err := env.ReadFile(filepath.Join(dir, "application_default_credentials.json")); err == nil {
			if cred := usable(fields, string(raw)); cred != nil {
				return cred, "gcloud application-default"
			}
		}
	}
	return nil, ""
}

// usable is the credential a key file makes, or nil when it is not a service
// account key.
func usable(fields []connector.Field, raw string) map[string]string {
	cred := idkit.Checked(fields, map[string]string{keyField: raw})
	if !idkit.Complete(fields, cred) {
		return nil
	}
	return cred
}

// gcloudDir is gcloud's configuration folder, or "" when it cannot be told.
func gcloudDir(env connector.Env) string {
	if dir, ok := env.Getenv("CLOUDSDK_CONFIG"); ok && dir != "" {
		return dir
	}
	if env.GOOS == "windows" {
		appdata, _ := env.Getenv("APPDATA")
		if appdata == "" {
			if env.Home == "" {
				return ""
			}
			appdata = filepath.Join(env.Home, "AppData", "Roaming")
		}
		return filepath.Join(appdata, "gcloud")
	}
	if env.Home == "" {
		return ""
	}
	return filepath.Join(env.Home, ".config", "gcloud")
}

// whoami asks Google for a token for the service account itself, with the
// source's read scopes. Google refusing the account is credential_refused; a
// refusal of the scopes is only a missing permission.
func whoami(ctx context.Context, client *connector.Client, raw string, scopes []string) error {
	a, why := parseKey(raw)
	if why != "" {
		return connector.Problemf(connector.CodeCredentialRefused, "the service account key could not be read")
	}
	base, err := client.BaseURL(defaultURL)
	if err != nil {
		return err
	}
	_, ok, err := a.token(ctx, client, base.String(), "", scopes)
	if err != nil {
		return err
	}
	if !ok {
		return connector.Problemf(connector.CodeMissingPermission, "Google would not give the service account a token for the scopes")
	}
	return nil
}
