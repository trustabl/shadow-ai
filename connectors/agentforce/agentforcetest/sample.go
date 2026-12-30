package agentforcetest

// The sample org's names, for tests, the fake command and a demo. None is a real
// org's: the ids have Salesforce's shape and nothing else.
const (
	SampleOrgID        = "00D5g00000FAKEORGA"
	SampleUserID       = "0055g00000FAKEUSRA"
	SampleClientID     = "3MVG9FakeConsumerKeyForTestsOnly"
	SampleClientSecret = "fake-client-secret-for-tests-only"
	// SampleSessionToken stands for the access token of a Salesforce CLI session.
	SampleSessionToken = "00D5g00000FAKEORGA!fake-cli-session-token"

	// SampleServiceAgent is an external agent with two versions: the second is
	// active, and the first's planner holds an action the agent no longer has.
	SampleServiceAgent = "0Xx5g0000000SVCAGT"
	// SampleEmployeeAgent is an internal agent with one version.
	SampleEmployeeAgent = "0Xx5g0000000EMPAGT"
	// SampleClassicBot is an Einstein bot, which is not an agent.
	SampleClassicBot = "0Xx5g0000000FAQBOT"
)

const (
	serviceV1, serviceV2, employeeV1, classicV1 = "0X95g000000SVCV1AA", "0X95g000000SVCV2AA", "0X95g000000EMPV1AA", "0X95g000000FAQV1AA"
	servicePlannerV1, servicePlannerV2          = "16j5g000000SVCV1PL", "16j5g000000SVCV2PL"
	employeePlanner                             = "16j5g000000EMPV1PL"
	orderTopic, hrTopic                         = "17y5g000000TOPORDR", "17y5g000000TOPHRAA"
)

// shipmentOperation is the record id an action made in the Agentforce Builder holds
// as the target of an external service action: an operation, which has no name.
const shipmentOperation = "1XO5g000000SHIPOP1"

// Sample is a small org: two agents, one Einstein bot, topics, actions of most kinds,
// an action in the library and no agent's, and an external service with its named
// credential.
func Sample() Fixture {
	// The shipping action is as the Builder makes it: the target is a record id, and
	// the name of the registration and the operation is in the Metadata.
	trackShipment := fn("1795g000000ACT03AA", "Track_Shipment", "Track shipment", "externalService", shipmentOperation, "", orderTopic)
	trackShipment["Metadata"] = map[string]any{
		"invocationTarget": "ShippingCarrierAPI.trackShipment", "invocationTargetType": "externalService", "masterLabel": "Track shipment",
	}
	return Fixture{
		OrgID: SampleOrgID, UserID: SampleUserID, ClientID: SampleClientID, ClientSecret: SampleClientSecret,
		SessionToken: SampleSessionToken,
		Objects: map[string][]map[string]any{
			"Organization": {{"Id": SampleOrgID, "Name": "Acme"}},
			"BotDefinition": {
				{"Id": SampleServiceAgent, "DeveloperName": "Customer_Service_Agent", "MasterLabel": "Customer Service Agent",
					"Type": "ExternalCopilot", "Description": "Answers customers about their orders."},
				{"Id": SampleEmployeeAgent, "DeveloperName": "Employee_Agent", "MasterLabel": "Agentforce Employee Agent",
					"Type": "InternalCopilot", "Description": "Helps employees with HR requests."},
				{"Id": SampleClassicBot, "DeveloperName": "Order_Status_Bot", "MasterLabel": "Order Status Bot", "Type": "Bot"},
			},
			"BotVersion": {
				{"Id": serviceV1, "BotDefinitionId": SampleServiceAgent, "DeveloperName": "v1", "VersionNumber": 1, "Status": "Inactive"},
				{"Id": serviceV2, "BotDefinitionId": SampleServiceAgent, "DeveloperName": "v2", "VersionNumber": 2, "Status": "Active"},
				{"Id": employeeV1, "BotDefinitionId": SampleEmployeeAgent, "DeveloperName": "v1", "VersionNumber": 1, "Status": "Active"},
				{"Id": classicV1, "BotDefinitionId": SampleClassicBot, "DeveloperName": "v1", "VersionNumber": 1, "Status": "Active"},
			},
			"GenAiPlannerDefinition": {
				{"Id": servicePlannerV1, "DeveloperName": "Customer_Service_Agent_v1", "MasterLabel": "Customer Service Agent",
					"PlannerType": "AiCopilot__ReAct", "LinkedBotVersionId": serviceV1},
				{"Id": servicePlannerV2, "DeveloperName": "Customer_Service_Agent_v2", "MasterLabel": "Customer Service Agent",
					"PlannerType": "AiCopilot__ReAct", "LinkedBotVersionId": serviceV2},
				{"Id": employeePlanner, "DeveloperName": "Employee_Agent_v1", "MasterLabel": "Agentforce Employee Agent",
					"PlannerType": "AiCopilot__ReAct", "LinkedBotVersionId": employeeV1},
			},
			"GenAiPluginDefinition": {
				{"Id": orderTopic, "DeveloperName": "Order_Management", "MasterLabel": "Order Management", "PlannerId": servicePlannerV2},
				{"Id": hrTopic, "DeveloperName": "HR_Requests", "MasterLabel": "HR requests", "PlannerId": employeePlanner},
			},
			"GenAiFunctionDefinition": {
				// The first version's action, gone from the second.
				fn("1795g000000ACT01AA", "Issue_Refund", "Issue refund", "flow", "Issue_Refund_Flow", servicePlannerV1, ""),
				fn("1795g000000ACT02AA", "Look_Up_Order_Status", "Look up order status", "flow", "Get_Order_Status", servicePlannerV2, ""),
				trackShipment,
				fn("1795g000000ACT04AA", "Create_Support_Case", "Create support case", "mcpTool", "zendesk_mcp.create_ticket", "", orderTopic),
				fn("1795g000000ACT05AA", "Answer_From_Knowledge", "Answer from knowledge", "retriever", "Knowledge_Retriever", "", orderTopic),
				fn("1795g000000ACT06AA", "Reset_Password", "Reset a password", "apex", "PasswordResetAction", "", hrTopic),
				fn("1795g000000ACT07AA", "Summarize_Record", "Summarize record", "standardInvocableAction", "summarizeRecord", "", hrTopic),
				fn("1795g000000ACT08AA", "Post_To_Slack", "Post to Slack", "slack", "postMessage", employeePlanner, ""),
				// In the library, no agent's yet.
				fn("1795g000000ACT09AA", "Draft_Email", "Draft an email", "generatePromptResponse", "Draft_Email_Template", "", ""),
			},
			// The shipping registration is tied to its named credential by lookup, as
			// an org with new-style named credentials ties it, with the old text
			// column empty; the weather one still has the text.
			"ExternalServiceRegistration": {
				{"Id": "0Pr5g000000SHIPAAA", "DeveloperName": "ShippingCarrierAPI", "MasterLabel": "Shipping carrier API", "Status": "Complete",
					"RegistrationProviderType": "Custom", "NamedCredential": nil, "NamedCredentialReferenceId": "0XA5g000000SHIPAAA"},
				{"Id": "0Pr5g000000WTHRAAA", "DeveloperName": "WeatherService", "MasterLabel": "Weather service", "Status": "Complete",
					"RegistrationProviderType": "Custom", "NamedCredential": "Weather_API", "NamedCredentialReferenceId": nil},
			},
			"NamedCredential": {
				{"Id": "0XA5g000000SHIPAAA", "DeveloperName": "Shipping_Carrier", "MasterLabel": "Shipping carrier", "NamedCredentialType": "SecuredEndpoint"},
				{"Id": "0XA5g000000WTHRAAA", "DeveloperName": "Weather_API", "MasterLabel": "Weather API", "NamedCredentialType": "SecuredEndpoint"},
			},
		},
	}
}

func fn(id, name, label, targetType, target, plannerID, pluginID string) map[string]any {
	row := map[string]any{
		"Id": id, "DeveloperName": name, "MasterLabel": label, "InvocationTargetType": targetType, "InvocationTarget": target,
		"PlannerId": nil, "PluginId": nil,
	}
	if plannerID != "" {
		row["PlannerId"] = plannerID
	}
	if pluginID != "" {
		row["PluginId"] = pluginID
	}
	return row
}
