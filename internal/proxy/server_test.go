package proxy

import (
	"net/http"
	"testing"

	"opencode-proxy-server/internal/config"
	"opencode-proxy-server/internal/opencode"
)

func TestAuthorized(t *testing.T) {
	t.Parallel()
	s := &Server{cfg: config.Config{APIKey: "secret"}}

	req := func(auth, xAPIKey string) *http.Request {
		r, _ := http.NewRequest(http.MethodPost, "/v1/messages", nil)
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		if xAPIKey != "" {
			r.Header.Set("x-api-key", xAPIKey)
		}
		return r
	}

	if !s.authorized(req("Bearer secret", "")) {
		t.Fatal("Bearer should pass")
	}
	if !s.authorized(req("", "secret")) {
		t.Fatal("x-api-key should pass")
	}
	if s.authorized(req("Bearer wrong", "")) {
		t.Fatal("wrong Bearer should fail")
	}
	if s.authorized(req("", "wrong")) {
		t.Fatal("wrong x-api-key should fail")
	}
	if s.authorized(req("", "")) {
		t.Fatal("missing credentials should fail")
	}

	open := &Server{cfg: config.Config{APIKey: ""}}
	if !open.authorized(req("", "")) {
		t.Fatal("empty API_KEY should allow all")
	}
}

func TestSplitModel(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in       string
		provider string
		model    string
	}{
		{"", "zai-coding-plan", "glm-5.2"},
		{"glm-4.5-air", "zai-coding-plan", "glm-4.5-air"},
		{"zai-coding-plan/glm-5.2", "zai-coding-plan", "glm-5.2"},
	}
	for _, tc := range cases {
		p, m := splitModel(tc.in)
		if p != tc.provider || m != tc.model {
			t.Fatalf("splitModel(%q) = %q/%q, want %q/%q", tc.in, p, m, tc.provider, tc.model)
		}
	}
}

func TestParseAssistantOutputJSON(t *testing.T) {
	t.Parallel()
	content, calls, isJSON := parseAssistantOutput(`{"answer":"ok"}`)
	if !isJSON || content != `{"answer":"ok"}` || len(calls) != 0 {
		t.Fatalf("unexpected parse: content=%q calls=%v json=%v", content, calls, isJSON)
	}
}

func TestParseAssistantOutputToolCalls(t *testing.T) {
	t.Parallel()
	raw := `{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"search","arguments":"{\"q\":\"x\"}"}}]}`
	_, calls, isJSON := parseAssistantOutput(raw)
	if isJSON || len(calls) != 1 || calls[0].Function.Name != "search" {
		t.Fatalf("unexpected tool calls: %+v json=%v", calls, isJSON)
	}
}

func TestMergeUsage(t *testing.T) {
	t.Parallel()
	out := mergeUsage(
		opencode.TokenUsage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120},
		opencode.TokenUsage{PromptTokens: 100, CompletionTokens: 30, TotalTokens: 130},
	)
	if out.CompletionTokens != 50 || out.PromptTokens != 100 {
		t.Fatalf("unexpected usage: %+v", out)
	}
}

func TestLooksIncomplete(t *testing.T) {
	t.Parallel()
	if !looksIncomplete("I'll wait for the subagent") {
		t.Fatal("expected incomplete")
	}
	if looksIncomplete("This is a long enough answer that should not be treated as incomplete because it exceeds the threshold for short suspicious delegation messages in the proxy.") {
		t.Fatal("expected complete")
	}
}
