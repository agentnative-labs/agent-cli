package subscription

import (
	"encoding/json"
	"errors"

	"github.com/agentnative-labs/agent-cli/internal/config"
)

// ChatGPT plan usage ("Sign in with ChatGPT", developers.openai.com/siwc). These values
// come from OpenAI's documentation and have not been exercised live yet.
const (
	chatGPTTitle = "ChatGPT"

	chatGPTAuthorizeURL = "https://auth.openai.com/api/accounts/authorize"
	chatGPTTokenURL     = "https://auth.openai.com/api/accounts/oauth/token"
	chatGPTRevokeURL    = "https://auth.openai.com/api/accounts/oauth/revoke"
	chatGPTIssuer       = "https://auth.openai.com"
	chatGPTResource     = "https://api.openai.com/v1"
	chatGPTAPIBaseURL   = "https://api.openai.com/v1"
	chatGPTModelsURL    = chatGPTAPIBaseURL + "/models"
	chatGPTCallbackPath = "/auth/callback"
	chatGPTPlanScope    = "chatgpt.tokens.use.direct"

	chatGPTDynamicClientID = "dynamic_agent_client"
	chatGPTAgentNameParam  = "agent_name_hint"
	chatGPTAgentName       = "agent-cli"
	// The parameter that carries the issued client id is not confirmed; client_id is the working assumption.
	chatGPTIssuedClientParam  = "client_id"
	chatGPTIssuedClientPrefix = "oaiapp_"
	chatGPTHostIDParam        = "ext_agent_host_id"
	chatGPTHostIDPrefix       = "urn:uuid:"

	paramResource = "resource"

	chatGPTModelListed = "list"

	chatGPTSignInText = "Continue with ChatGPT"
	chatGPTPlanNote   = "Model requests through this provider use your ChatGPT plan's allowance."
	chatGPTManageURL  = "https://chatgpt.com/settings/usage"
)

var chatGPTScopes = []string{"openid", "profile", "email", "offline_access", "resource.invoke", chatGPTPlanScope}

// ChatGPT is the description of ChatGPT plan usage.
var ChatGPT = Provider{
	Type:               config.ProviderChatGPT,
	Title:              chatGPTTitle,
	AuthorizeURL:       chatGPTAuthorizeURL,
	TokenURL:           chatGPTTokenURL,
	RevokeURL:          chatGPTRevokeURL,
	Issuer:             chatGPTIssuer,
	Scopes:             chatGPTScopes,
	RequiredScope:      chatGPTPlanScope,
	ResourceParam:      paramResource,
	Resource:           chatGPTResource,
	CallbackPath:       chatGPTCallbackPath,
	DynamicClientID:    chatGPTDynamicClientID,
	FirstSignInParams:  map[string]string{chatGPTAgentNameParam: chatGPTAgentName},
	IssuedClientParam:  chatGPTIssuedClientParam,
	IssuedClientPrefix: chatGPTIssuedClientPrefix,
	HostIDParam:        chatGPTHostIDParam,
	HostIDPrefix:       chatGPTHostIDPrefix,
	ModelsURL:          chatGPTModelsURL,
	DecodeModels:       decodeChatGPTModels,
	APIBaseURL:         chatGPTAPIBaseURL,
	SignInText:         chatGPTSignInText,
	PlanNote:           chatGPTPlanNote,
	ManageURL:          chatGPTManageURL,
}

func decodeChatGPTModels(body []byte) ([]Model, error) {
	var r struct {
		Models []struct {
			Slug        string `json:"slug"`
			DisplayName string `json:"display_name"`
			Visibility  string `json:"visibility"`
			// A response without the field leaves the window unknown.
			ContextWindow int `json:"context_window"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, errors.New("models response is not the expected JSON")
	}
	var out []Model
	for _, m := range r.Models {
		if m.Visibility == chatGPTModelListed && m.Slug != "" {
			out = append(out, Model{Slug: m.Slug, DisplayName: m.DisplayName, ContextWindow: m.ContextWindow})
		}
	}
	return out, nil
}
