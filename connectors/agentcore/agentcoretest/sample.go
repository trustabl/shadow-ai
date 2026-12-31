package agentcoretest

// The sample account's resources, for tests and a demo. The ids
// have AWS's documented shapes and nothing else.
const (
	SampleRegion       = "us-east-1"
	SampleSupportAgent = "support_agent-Ab3dE5gH7j"
	SampleTicketServer = "ticket_mcp-Kx9Lm2Np4q"
	SampleFailedAgent  = "broken_agent-Zz0Yy1Xx2w"
	SampleGateway      = "support-gateway-a1b2c3d4e5"
	arnPrefix          = "arn:aws:bedrock-agentcore:" + SampleRegion + ":" + SampleAccount + ":"
)

// Sample is a small account in one region: an agent runtime from a container image,
// an MCP server runtime from code, a runtime that failed to create, and a gateway with
// three MCP targets and one HTTP target. AWS lets a gateway have both only without
// the protocol type.
func Sample() Fixture {
	return Fixture{
		AccessKeyID: SampleAccessKeyID, SecretAccessKey: SampleSecretAccessKey,
		Regions: map[string]Region{SampleRegion: {
			Runtimes: []map[string]any{
				{
					"agentRuntimeArn": arnPrefix + "runtime/" + SampleSupportAgent, "agentRuntimeId": SampleSupportAgent,
					"agentRuntimeName": "support_agent", "agentRuntimeVersion": "3", "status": "READY",
					"description": "Answers customers", "lastUpdatedAt": 1794067200,
					"agentRuntimeArtifact": map[string]any{"containerConfiguration": map[string]any{
						"containerUri": SampleAccount + ".dkr.ecr.us-east-1.amazonaws.com/support-agent:3"}},
					"protocolConfiguration": map[string]any{"serverProtocol": "HTTP"},
					"environmentVariables":  map[string]any{"MODEL_ID": "anthropic.claude-sonnet", "SECRET_TOKEN": "never-read"},
				},
				{
					"agentRuntimeArn": arnPrefix + "runtime/" + SampleTicketServer, "agentRuntimeId": SampleTicketServer,
					"agentRuntimeName": "ticket_mcp", "agentRuntimeVersion": "1", "status": "READY", "lastUpdatedAt": 1794067200,
					"agentRuntimeArtifact": map[string]any{"codeConfiguration": map[string]any{
						"runtime": "PYTHON_3_12", "entryPoint": []string{"server.py"}}},
					"protocolConfiguration": map[string]any{"serverProtocol": "MCP"},
				},
				{
					"agentRuntimeArn": arnPrefix + "runtime/" + SampleFailedAgent, "agentRuntimeId": SampleFailedAgent,
					"agentRuntimeName": "broken_agent", "agentRuntimeVersion": "1", "status": "CREATE_FAILED", "lastUpdatedAt": 1794067200,
				},
			},
			Gateways: []map[string]any{{
				"gatewayArn": arnPrefix + "gateway/" + SampleGateway, "gatewayId": SampleGateway,
				"gatewayUrl": "https://" + SampleGateway + ".gateway.bedrock-agentcore.us-east-1.amazonaws.com/mcp",
				"name":       "support-gateway", "status": "READY", "authorizerType": "CUSTOM_JWT",
				"createdAt": 1794067200, "updatedAt": 1794067200,
			}},
			Targets: map[string][]map[string]any{SampleGateway: {
				{"targetId": "TGTLAMBDA1", "name": "refunds", "status": "READY", "targetType": "LAMBDA",
					"targetConfiguration": map[string]any{"mcp": map[string]any{"lambda": map[string]any{
						"lambdaArn": "arn:aws:lambda:us-east-1:" + SampleAccount + ":function:refund-handler", "toolSchema": map[string]any{}}}}},
				{"targetId": "TGTOPENAPI", "name": "orders-api", "status": "READY", "targetType": "OPEN_API_SCHEMA",
					"targetConfiguration": map[string]any{"mcp": map[string]any{"openApiSchema": map[string]any{
						"s3": map[string]any{"uri": "s3://specs/orders.json"}}}}},
				{"targetId": "TGTMCPSRV1", "name": "tickets", "status": "READY", "targetType": "MCP_SERVER",
					"targetConfiguration": map[string]any{"mcp": map[string]any{"mcpServer": map[string]any{
						"endpoint": "https://mcp.tickets.example.com/mcp?tenant=acme"}}}},
				{"targetId": "TGTRUNTIME", "name": "ticket-runtime", "status": "READY", "targetType": "AGENTCORE_RUNTIME",
					"targetConfiguration": map[string]any{"http": map[string]any{"agentcoreRuntime": map[string]any{
						"arn": arnPrefix + "runtime/" + SampleTicketServer}}}},
			}},
		}},
	}
}
