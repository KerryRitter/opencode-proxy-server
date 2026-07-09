package proxy

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"opencode-proxy-server/internal/opencode"
)

const langchainToolGuard = "OpenCode agent tools are disabled. When you need to call a function, respond with ONLY a JSON tool_calls object (no markdown). The Python client executes tools locally (e.g. web_search). Do NOT spawn subagents, delegate tasks, or read local files."

type responseFormat struct {
	Type       string `json:"type"`
	JSONSchema *struct {
		Name   string         `json:"name"`
		Schema map[string]any `json:"schema"`
		Strict bool           `json:"strict"`
	} `json:"json_schema"`
}

type toolDef struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func enrichSystem(system string, req chatRequest, disableTools bool) string {
	var blocks []string
	if strings.TrimSpace(system) != "" {
		blocks = append(blocks, system)
	}

	if req.ResponseFormat != nil {
		switch req.ResponseFormat.Type {
		case "json_schema":
			if req.ResponseFormat.JSONSchema != nil {
				schema, _ := json.Marshal(req.ResponseFormat.JSONSchema.Schema)
				blocks = append(blocks, fmt.Sprintf(
					"CRITICAL OUTPUT RULE: Respond with ONLY valid JSON (no markdown fences, no commentary) matching this schema exactly:\n%s",
					string(schema),
				))
			}
		case "json_object":
			blocks = append(blocks, "CRITICAL OUTPUT RULE: Respond with ONLY a valid JSON object (no markdown fences, no commentary).")
		}
	}

	if len(req.Tools) > 0 {
		var toolLines []string
		for _, t := range req.Tools {
			if t.Type != "function" {
				continue
			}
			params, _ := json.Marshal(t.Function.Parameters)
			toolLines = append(toolLines, fmt.Sprintf(
				"- %s: %s\n  parameters: %s",
				t.Function.Name,
				t.Function.Description,
				string(params),
			))
		}
		blocks = append(blocks, `You have these callable functions:
`+strings.Join(toolLines, "\n")+`

When you MUST call one or more functions, respond with ONLY this JSON object (no markdown):
{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"FUNCTION_NAME","arguments":"{\"key\":\"value\"}"}}]}

When no function call is needed, respond with normal assistant text (not JSON).`)
		if disableTools {
			blocks = append(blocks, langchainToolGuard)
		}
	} else if disableTools {
		blocks = append(blocks, toolGuard)
	}

	return strings.Join(blocks, "\n\n")
}

func parseAssistantOutput(text string) (content string, toolCalls []toolCall, isJSON bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil, false
	}

	if extracted := extractJSONObject(text); extracted != "" {
		var payload map[string]any
		if err := json.Unmarshal([]byte(extracted), &payload); err == nil {
			if raw, ok := payload["tool_calls"]; ok {
				if calls := decodeToolCalls(raw); len(calls) > 0 {
					return "", calls, false
				}
			}
			return extracted, nil, true
		}
	}

	return stripFunctionCalls(text, true), nil, false
}

func decodeToolCalls(raw any) []toolCall {
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var calls []toolCall
	if err := json.Unmarshal(b, &calls); err != nil {
		return nil
	}
	for i := range calls {
		if calls[i].ID == "" {
			calls[i].ID = fmt.Sprintf("call_%d", i+1)
		}
		if calls[i].Type == "" {
			calls[i].Type = "function"
		}
	}
	return calls
}

func extractJSONObject(text string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "```") {
		re := regexp.MustCompile("(?s)```(?:json)?\\s*([\\s\\S]*?)```")
		if m := re.FindStringSubmatch(text); len(m) == 2 {
			text = strings.TrimSpace(m[1])
		}
	}
	if strings.HasPrefix(text, "{") && strings.HasSuffix(text, "}") {
		return text
	}
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start >= 0 && end > start {
		return text[start : end+1]
	}
	return ""
}

func buildParts(messages []chatMessage) (parts []opencode.MessagePart, system string) {
	var systemChunks []string
	for _, m := range messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		switch role {
		case "system":
			if text := normalizeContent(m.Content); text != "" {
				systemChunks = append(systemChunks, text)
			}
		case "tool":
			text := normalizeContent(m.Content)
			name := m.Name
			if name == "" {
				name = m.ToolCallID
			}
			parts = append(parts, opencode.MessagePart{
				Type: "text",
				Text: fmt.Sprintf("TOOL(%s): %s", name, text),
			})
		case "assistant":
			text := normalizeContent(m.Content)
			if len(m.ToolCalls) > 0 {
				b, _ := json.Marshal(m.ToolCalls)
				parts = append(parts, opencode.MessagePart{
					Type: "text",
					Text: "ASSISTANT(tool_calls): " + string(b),
				})
			}
			if text != "" {
				parts = append(parts, opencode.MessagePart{
					Type: "text",
					Text: "ASSISTANT: " + text,
				})
			}
		default:
			text := normalizeContent(m.Content)
			if text == "" {
				continue
			}
			label := strings.ToUpper(role)
			if m.Name != "" {
				label += "(" + m.Name + ")"
			}
			parts = append(parts, opencode.MessagePart{
				Type: "text",
				Text: label + ": " + text,
			})
		}
	}
	return parts, strings.Join(systemChunks, "\n\n")
}

func finishReason(toolCalls []toolCall) string {
	if len(toolCalls) > 0 {
		return "tool_calls"
	}
	return "stop"
}

func assistantMessage(content string, reasoning string, toolCalls []toolCall) map[string]any {
	msg := map[string]any{
		"role":    "assistant",
		"content": content,
	}
	if reasoning != "" {
		msg["reasoning_content"] = reasoning
	}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
		msg["content"] = nilIfEmpty(content)
	}
	return msg
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
