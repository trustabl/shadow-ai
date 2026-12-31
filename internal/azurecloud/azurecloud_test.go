package azurecloud

import (
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector/connectortest"
)

const command = "az cloud show --query name --output tsv"

func TestVariables(t *testing.T) {
	for _, tc := range []struct {
		host, name, cloud string
		// cli is the cloud that the Azure CLI is set up for. It is "" when it is not here.
		cli string
		// since is what the note names, or "" for no note.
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
		{name: "AzureStackCloud", since: "AZURE_ENVIRONMENT"},
		{name: "AzureBleuCloud", since: "AZURE_ENVIRONMENT"},
		{host: "https://login.microsoftonline.com", name: "AzureUSGovernment", since: "AZURE_ENVIRONMENT"},
		{cloud: "AzureCloud"},
		{cloud: "AzureUSGovernment", since: "AZURE_CLOUD_NAME"},
		{cloud: "CorpStack", since: "AZURE_CLOUD_NAME"},
		{cli: "AzureCloud"},
		{cli: "AzureUSGovernment", since: "the Azure CLI is set up for"},
		{name: "production", cli: "CorpStack", since: "the Azure CLI is set up for"},
		// A sign-in server is for this very login, and the CLI has one of its own.
		{host: "https://login.microsoftonline.com", cli: "AzureUSGovernment"},
	} {
		fake := connectortest.FakeEnv{Vars: map[string]string{"AZURE_AUTHORITY_HOST": tc.host, "AZURE_ENVIRONMENT": tc.name, "AZURE_CLOUD_NAME": tc.cloud}}
		if tc.cli != "" {
			fake.Output = map[string][]byte{command: []byte(tc.cli + "\n")}
		}
		note := Variables(t.Context(), fake.Env(), "AZURE_CLIENT_SECRET")
		if (note != "") != (tc.since != "") || !strings.Contains(note, tc.since) {
			t.Errorf("%+v: note %q", tc, note)
		}
		for _, value := range []string{tc.host, tc.name, tc.cloud, tc.cli} {
			if value != "" && strings.Contains(note, value) {
				t.Errorf("%+v: the note holds a value: %q", tc, note)
			}
		}
	}
}

func TestCLI(t *testing.T) {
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
		if note := CLI(t.Context(), connectortest.FakeEnv{Output: tc.output}.Env()); (note != "") != (tc.note != "") || !strings.Contains(note, tc.note) {
			t.Errorf("%s: note %q", name, note)
		}
	}
}
