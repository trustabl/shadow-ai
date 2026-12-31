package ecstest

import "strings"

// The sample account's names, for tests, the fake command and a demo.
const (
	SampleCluster    = "arn:aws:ecs:us-east-1:" + SampleAccount + ":cluster/agents"
	SampleAgentImage = SampleAccount + ".dkr.ecr.us-east-1.amazonaws.com/support-agent"
)

// The sample's image digests.
var (
	SampleAgentDigest = "sha256:" + strings.Repeat("5a", 32)
	SampleBatchDigest = "sha256:" + strings.Repeat("6b", 32)
	sampleWebDigest   = "sha256:" + strings.Repeat("7c", 32)
)

func taskARN(id string) string {
	return "arn:aws:ecs:us-east-1:" + SampleAccount + ":task/agents/" + id
}

func definitionARN(family string, revision string) string {
	return "arn:aws:ecs:us-east-1:" + SampleAccount + ":task-definition/" + family + ":" + revision
}

// Sample is one cluster: a service of two tasks with a model provider's key in a
// secret, a batch task labelled an agent by its owner, a web service with no sign, and
// a task still pulling its image, with no digest yet.
func Sample() Fixture {
	agentDef, batchDef, webDef := definitionARN("support-agent", "3"), definitionARN("batch-summarizer", "7"), definitionARN("web", "12")
	running := func(id, group, def string, containers ...map[string]any) map[string]any {
		return map[string]any{"taskArn": taskARN(id), "clusterArn": SampleCluster, "group": group, "taskDefinitionArn": def,
			"lastStatus": "RUNNING", "desiredStatus": "RUNNING", "containers": containers}
	}
	container := func(name, image, digest string) map[string]any {
		if digest == "" {
			return map[string]any{"name": name, "image": image, "lastStatus": "PENDING"}
		}
		return map[string]any{"name": name, "image": image, "lastStatus": "RUNNING", "imageDigest": digest}
	}
	return Fixture{
		AccessKeyID: SampleAccessKeyID, SecretAccessKey: SampleSecretAccessKey,
		Regions: map[string]Region{SampleRegion: {
			Clusters: map[string][]map[string]any{SampleCluster: {
				running("0a1b2c3d4e5f60718293a4b5c6d7e8f9", "service:support-agent", agentDef, container("agent", SampleAgentImage+":3", SampleAgentDigest)),
				running("1a1b2c3d4e5f60718293a4b5c6d7e8f9", "service:support-agent", agentDef, container("agent", SampleAgentImage+":3", SampleAgentDigest)),
				running("2a1b2c3d4e5f60718293a4b5c6d7e8f9", "family:batch-summarizer", batchDef, container("summarizer", "ghcr.io/acme/summarizer:1.4", SampleBatchDigest)),
				running("3a1b2c3d4e5f60718293a4b5c6d7e8f9", "service:web", webDef, container("web", "public.ecr.aws/nginx/nginx:1.27", sampleWebDigest)),
				running("4a1b2c3d4e5f60718293a4b5c6d7e8f9", "service:support-agent", agentDef, container("agent", SampleAgentImage+":4", "")),
			}},
			Definitions: map[string]map[string]any{
				agentDef: {"family": "support-agent", "revision": 3, "containerDefinitions": []any{map[string]any{
					"name": "agent", "image": SampleAgentImage + ":3",
					"environment": []any{map[string]any{"name": "LOG_LEVEL", "value": "info"}},
					"secrets":     []any{map[string]any{"name": "OPENAI_API_KEY", "valueFrom": "arn:aws:secretsmanager:us-east-1:" + SampleAccount + ":secret:openai-never-read"}},
				}}},
				batchDef: {"family": "batch-summarizer", "revision": 7, "containerDefinitions": []any{map[string]any{
					"name": "summarizer", "image": "ghcr.io/acme/summarizer:1.4",
					"dockerLabels": map[string]any{"trustabl.ai/agent": "true"},
				}}},
				webDef: {"family": "web", "revision": 12, "containerDefinitions": []any{map[string]any{
					"name": "web", "image": "public.ecr.aws/nginx/nginx:1.27",
					"environment": []any{map[string]any{"name": "PORT", "value": "8080"}},
				}}},
			},
		}},
	}
}
