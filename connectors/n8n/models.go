package n8n

import "strings"

// providerOf is the model provider of a "provider/model" string, as n8n's Agents
// section names it: the part before the first slash. It is empty when there is no
// slash or nothing before it.
func providerOf(model string) string {
	provider, _, ok := strings.Cut(model, "/")
	if !ok {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(provider))
}

// chatModelProviders names the provider of a chat model node by the last segment of
// its type.
var chatModelProviders = map[string]string{
	"lmChatOpenAi": "openai", "lmOpenAi": "openai",
	"lmChatAnthropic":            "anthropic",
	"lmChatGoogleGemini":         "google",
	"lmChatGoogleVertex":         "google-vertex",
	"lmChatAzureOpenAi":          "azure-openai",
	"lmChatAwsBedrock":           "aws-bedrock",
	"lmChatXAiGrok":              "xai",
	"lmChatGroq":                 "groq",
	"lmChatOpenRouter":           "openrouter",
	"lmChatDeepSeek":             "deepseek",
	"lmChatCohere":               "cohere",
	"lmCohere":                   "cohere",
	"lmChatMistralCloud":         "mistral",
	"lmChatVercelAiGateway":      "vercel",
	"lmChatNvidia":               "nvidia",
	"lmChatMoonshot":             "moonshotai",
	"lmChatAlibabaCloud":         "alibaba",
	"lmChatMinimax":              "minimax",
	"lmChatDatabricks":           "databricks",
	"lmChatOllama":               "ollama",
	"lmOllama":                   "ollama",
	"lmChatLemonade":             "lemonade",
	"lmLemonade":                 "lemonade",
	"lmChatCustomEndpoint":       "custom-endpoint",
	"lmOpenHuggingFaceInference": "huggingface",
}

// chatModelProvider is the model provider of a chat model node type: the table's
// name, else what follows lmChat (or lm) in lower case. It is empty when nothing
// follows.
func chatModelProvider(nodeType string) string {
	name := nodeType[strings.LastIndex(nodeType, ".")+1:]
	if p, ok := chatModelProviders[name]; ok {
		return p
	}
	if rest, ok := strings.CutPrefix(name, "lmChat"); ok {
		name = rest
	} else if rest, ok := strings.CutPrefix(name, "lm"); ok {
		name = rest
	}
	return strings.ToLower(name)
}
