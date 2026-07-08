package proxy

import (
	"net/http"

	"opencode-proxy-server/internal/opencode"
)

func writeOpenAIError(w http.ResponseWriter, status int, message, errType, code string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{
			"message": message,
			"type":    errType,
			"code":    code,
		},
	})
}

func usageMap(u opencode.TokenUsage) map[string]int {
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	return map[string]int{
		"prompt_tokens":     u.PromptTokens,
		"completion_tokens": u.CompletionTokens,
		"total_tokens":      total,
	}
}

func mergeUsage(a, b opencode.TokenUsage) opencode.TokenUsage {
	out := a
	if b.PromptTokens > out.PromptTokens {
		out.PromptTokens = b.PromptTokens
	}
	out.CompletionTokens += b.CompletionTokens
	out.TotalTokens = out.PromptTokens + out.CompletionTokens
	return out
}
