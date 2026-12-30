// Package all lists every connector built into trustabl-discover. The
// command-line tool reads it. A connector is added by naming it in
// Connectors.
package all

import (
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/a2acards"
	"github.com/trustabl/shadow-ai/connectors/agent365"
	"github.com/trustabl/shadow-ai/connectors/agentcore"
	"github.com/trustabl/shadow-ai/connectors/agentforce"
	"github.com/trustabl/shadow-ai/connectors/chromeenterprise"
	"github.com/trustabl/shadow-ai/connectors/contextforge"
	"github.com/trustabl/shadow-ai/connectors/copilotstudio"
	"github.com/trustabl/shadow-ai/connectors/ecs"
	"github.com/trustabl/shadow-ai/connectors/entra"
	"github.com/trustabl/shadow-ai/connectors/fleet"
	"github.com/trustabl/shadow-ai/connectors/google"
	"github.com/trustabl/shadow-ai/connectors/jaeger"
	"github.com/trustabl/shadow-ai/connectors/kubernetes"
	"github.com/trustabl/shadow-ai/connectors/litellm"
	"github.com/trustabl/shadow-ai/connectors/m365"
	"github.com/trustabl/shadow-ai/connectors/n8n"
	"github.com/trustabl/shadow-ai/connectors/okta"
	"github.com/trustabl/shadow-ai/connectors/onepassword"
	"github.com/trustabl/shadow-ai/connectors/openaifrontier"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry"
	"github.com/trustabl/shadow-ai/connectors/slack"
	"github.com/trustabl/shadow-ai/connectors/tempo"
	"github.com/trustabl/shadow-ai/repos"
)

// Connectors returns a fresh value of every built-in connector, in id order.
// No two calls share a connector that holds state. Making them reads nothing
// and calls nothing.
//
// The four repo connectors get no code scan here. Listing them, detecting
// them and connecting them do not need one, and a pass of one reports that
// no code scan is set up until the full run gives them one.
func Connectors() []connector.Connector {
	r := repos.All(nil) // azure-devops, bitbucket, github, gitlab
	return []connector.Connector{
		a2acards.New(),         // a2a-cards
		agent365.New(),         // agent-365
		agentforce.New(),       // agentforce
		r[0],                   // azure-devops
		agentcore.New(),        // bedrock-agentcore
		r[1],                   // bitbucket
		chromeenterprise.New(), // chrome-enterprise
		ecs.New(),              // cloud-ecs
		kubernetes.New(),       // cluster-kubernetes
		contextforge.New(),     // contextforge
		copilotstudio.New(),    // copilot-studio
		entra.New(),            // entra
		fleet.New(),            // fleet
		r[2],                   // github
		r[3],                   // gitlab
		google.New(),           // google-workspace
		jaeger.New(),           // jaeger
		litellm.New(),          // litellm
		m365.New(),             // m365
		n8n.New(),              // n8n
		okta.New(),             // okta
		onepassword.New(),      // onepassword
		openaifrontier.New(),   // openai-frontier
		opentelemetry.New(),    // opentelemetry
		slack.New(),            // slack
		tempo.New(),            // tempo
	}
}

// Registry builds the registry of every built-in connector.
func Registry() (*connector.Registry, error) {
	return connector.NewRegistry(Connectors()...)
}

// RolesOnlyRegistry is Registry for the Docker image. The sources that read
// AWS do it there with an IAM role only, and take no key.
func RolesOnlyRegistry() (*connector.Registry, error) {
	list := Connectors()
	for i, c := range list {
		switch c.(type) {
		case *agentcore.Connector:
			list[i] = agentcore.NewRolesOnly()
		case *ecs.Connector:
			list[i] = ecs.NewRolesOnly()
		}
	}
	return connector.NewRegistry(list...)
}
