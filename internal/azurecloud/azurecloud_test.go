package azurecloud

import (
	"context"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector/connectortest"
)

func TestVariables(t *testing.T) {
	for _, tc := range []struct {
		host, name string
		// since is the variable that the note names, or "" for no note.
		since string
	}{
		{},
		{host: "https://login.microsoftonline.com"},
		{host: " https://LOGIN.microsoftonline.com:443/ "},
		{host: "login.microsoftonline.com"},
		{host: "https://login.windows.net/common"},
		{host: "https://login.microsoftonline.us", since: "AZURE_AUTHORITY_HOST"},
		{host: "login.chinacloudapi.cn", since: "AZURE_AUTHORITY_HOST"},
		{host: "https://login.microsoftonline.com.corp.test", since: "AZURE_AUTHORITY_HOST"},
		{host: "https://login.microsoftonline.com@corp.test", since: "AZURE_AUTHORITY_HOST"},
		{host: "://", since: "AZURE_AUTHORITY_HOST"},
		{name: "AzureCloud"},
		{name: "AzurePublicCloud"},
		{name: "production"},
		{name: "AzureUSGovernmentCloud", since: "AZURE_ENVIRONMENT"},
		{name: "AZURECHINACLOUD", since: "AZURE_ENVIRONMENT"},
		{host: "https://login.microsoftonline.com", name: "AzureUSGovernment", since: "AZURE_ENVIRONMENT"},
	} {
		env := connectortest.FakeEnv{Vars: map[string]string{"AZURE_AUTHORITY_HOST": tc.host, "AZURE_ENVIRONMENT": tc.name}}.Env()
		note := Variables(env, "AZURE_CLIENT_SECRET")
		if (note != "") != (tc.since != "") || !strings.Contains(note, tc.since) {
			t.Errorf("host %q, environment %q: note %q", tc.host, tc.name, note)
		}
	}
}

func TestCLI(t *testing.T) {
	const command = "az cloud show --query name --output tsv"
	for name, tc := range map[string]struct {
		output map[string][]byte
		note   string
	}{
		"the public cloud":                {map[string][]byte{command: []byte("AzureCloud\r\n")}, ""},
		"another cloud":                   {map[string][]byte{command: []byte("AzureChinaCloud\n")}, "is set up for another cloud"},
		"one of a company's":              {map[string][]byte{command: []byte("CorpStack\n")}, "is set up for another cloud"},
		"no answer":                       {map[string][]byte{command: []byte("\n")}, "does not say"},
		"a command that az does not know": {nil, "does not say"},
	} {
		if note := CLI(context.Background(), connectortest.FakeEnv{Output: tc.output}.Env()); (note != "") != (tc.note != "") || !strings.Contains(note, tc.note) {
			t.Errorf("%s: note %q", name, note)
		}
	}
}
