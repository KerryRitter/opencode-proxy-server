package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"opencode-proxy-server/internal/opencode"
)

// anthropic_compat implements a subset of the Anthropic Messages API
// (POST /v1/messages, POST /v1/messages/count_tokens) on top of the opencode
// backend. It lets an Anthropic-native client (e.g. Claude Code) drive the
// local OpenCode model. Auth matches the OpenAI routes (Bearer or x-api-key).
// Every request is force-mapped to ANTHROPIC_MODEL regardless of the
// "claude-*" id the client asks for.

const anthropicToolGuard = "Tool execution is client-side. When you need to call a function, respond with ONLY the tool_calls JSON object described below (no markdown, no prose). The calling client runs the tool and returns its result. Do NOT claim you cannot run tools."

type anthropicRequest struct {
	Model         string             `json:"model"`
	MaxTokens     int                `json:"max_tokens"`
	System        json.RawMessage    `json:"system"`
	Messages      []anthropicMessage `json:"messages"`
	Tools         []anthropicTool    `json:"tools"`
	ToolChoice    json.RawMessage    `json:"tool_choice"`
	Stream        bool               `json:"stream"`
	StopSequences []string           `json:"stop_sequences"`
}

type anthropicMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

type anthropicBlock struct {
	Type string `json:"type"`
	// text
	Text string `json:"text"`
	// tool_use
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
	// tool_result
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

// anthropicText flattens a string-or-blocks value into plain text.
func anthropicText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []anthropicBlock
	if json.Unmarshal(raw, &blocks) == nil {
		var b strings.Builder
		for _, blk := range blocks {
			switch blk.Type {
			case "text":
				b.WriteString(blk.Text)
			case "tool_result":
				fmt.Fprintf(&b, "TOOL_RESULT(%s): %s\n", blk.ToolUseID, anthropicText(blk.Content))
			case "tool_use":
				in, _ := json.Marshal(blk.Input)
				fmt.Fprintf(&b, "TOOL_USE(%s %s): %s\n", blk.ID, blk.Name, string(in))
			case "image":
				b.WriteString("[image omitted]")
			}
		}
		return b.String()
	}
	return ""
}

func buildPartsAnthropic(messages []anthropicMessage) []opencode.MessagePart {
	var parts []opencode.MessagePart
	for _, m := range messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		text := anthropicText(m.Content)
		if strings.TrimSpace(text) == "" {
			continue
		}
		parts = append(parts, opencode.MessagePart{
			Type: "text",
			Text: strings.ToUpper(role) + ": " + text,
		})
	}
	return parts
}

func enrichSystemAnthropic(system string, tools []anthropicTool) string {
	var blocks []string
	if strings.TrimSpace(system) != "" {
		blocks = append(blocks, system)
	}
	if len(tools) > 0 {
		var lines []string
		for _, t := range tools {
			if strings.TrimSpace(t.Name) == "" {
				continue
			}
			params, _ := json.Marshal(t.InputSchema)
			lines = append(lines, fmt.Sprintf("- %s: %s\n  parameters: %s", t.Name, t.Description, string(params)))
		}
		if len(lines) > 0 {
			blocks = append(blocks, `You have these callable functions:
`+strings.Join(lines, "\n")+`

When you MUST call one or more functions, respond with ONLY this JSON object (no markdown):
{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"FUNCTION_NAME","arguments":"{\"key\":\"value\"}"}}]}

When no function call is needed, respond with normal assistant text (not JSON).`)
			blocks = append(blocks, anthropicToolGuard)
		}
	}
	return strings.Join(blocks, "\n\n")
}

func anthropicToolID(id string) string {
	if strings.HasPrefix(id, "toolu_") {
		return id
	}
	if id == "" {
		return fmt.Sprintf("toolu_%d", time.Now().UnixNano())
	}
	return "toolu_" + id
}

// toolUseBlocks maps parsed OpenAI-style tool_calls to Anthropic tool_use blocks.
func toolUseBlocks(calls []toolCall) []map[string]any {
	out := make([]map[string]any, 0, len(calls))
	for _, c := range calls {
		var input any
		if json.Unmarshal([]byte(c.Function.Arguments), &input) != nil || input == nil {
			input = map[string]any{}
		}
		out = append(out, map[string]any{
			"type":  "tool_use",
			"id":    anthropicToolID(c.ID),
			"name":  c.Function.Name,
			"input": input,
		})
	}
	return out
}

func (s *Server) anthropicModelRef() (providerID, modelID string) {
	return splitModel(s.cfg.AnthropicModel)
}

// runAnthropicPrompt drives one opencode round-trip (with the same
// continue-if-truncated retry as the OpenAI path) and returns the final text,
// any parsed tool calls, and token usage.
func (s *Server) runAnthropicPrompt(ctx context.Context, providerID, modelID, system string, parts []opencode.MessagePart) (string, []toolCall, opencode.TokenUsage, error) {
	var usage opencode.TokenUsage
	session, err := s.client.CreateSession(ctx, "anthropic-proxy")
	if err != nil {
		s.metrics.IncBackend()
		return "", nil, usage, err
	}
	defer s.client.DeleteSession(context.Background(), session.ID)

	msg, err := s.client.Prompt(ctx, session.ID, s.promptRequest(providerID, modelID, system, parts, true))
	if err != nil {
		s.metrics.IncBackend()
		return "", nil, usage, err
	}
	usage = msg.Usage()
	content, _ := opencode.ExtractText(msg)

	if looksIncomplete(content) {
		if err := s.client.WaitForIdle(ctx, session.ID, 500*time.Millisecond); err == nil {
			cont, cerr := s.client.Prompt(ctx, session.ID, s.promptRequest(providerID, modelID, system, []opencode.MessagePart{
				{Type: "text", Text: "Continue and finish your previous answer. Deliver the complete final document now."},
			}, true))
			if cerr == nil {
				usage = mergeUsage(usage, cont.Usage())
				if c, _ := opencode.ExtractText(cont); c != "" {
					content = c
				}
			}
		}
	}

	parsed, toolCalls, _ := parseAssistantOutput(content)
	if parsed != "" {
		content = parsed
	}
	s.metrics.AddTokens(usage.PromptTokens, usage.CompletionTokens)
	return content, toolCalls, usage, nil
}

func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	s.metrics.IncRequests()
	s.metrics.IncChat()

	var req anthropicRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.metrics.IncError()
		writeAnthropicError(w, http.StatusBadRequest, "invalid json: "+err.Error(), "invalid_request_error")
		return
	}
	if len(req.Messages) == 0 {
		s.metrics.IncError()
		writeAnthropicError(w, http.StatusBadRequest, "messages array is required", "invalid_request_error")
		return
	}

	start := time.Now()
	queueWait := time.Duration(0)
	timeout := time.Duration(s.cfg.RequestTimeoutSecs) * time.Second

	err := s.queue.run(r.Context(), timeout, &queueWait, func(ctx context.Context) error {
		if req.Stream {
			return s.messagesStream(ctx, w, req)
		}
		return s.messagesJSON(ctx, w, req)
	})
	s.metrics.AddQueueWait(queueWait)
	s.metrics.AddLatency(time.Since(start))

	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		s.metrics.IncError()
		status := http.StatusInternalServerError
		errType := "api_error"
		if strings.Contains(err.Error(), "timeout") {
			status = http.StatusGatewayTimeout
			errType = "timeout_error"
		}
		if !req.Stream {
			writeAnthropicError(w, status, err.Error(), errType)
		}
		return
	}
	s.metrics.IncOK()
}

func (s *Server) messagesJSON(ctx context.Context, w http.ResponseWriter, req anthropicRequest) error {
	providerID, modelID := s.anthropicModelRef()
	parts := buildPartsAnthropic(req.Messages)
	system := enrichSystemAnthropic(anthropicText(req.System), req.Tools)
	if len(parts) == 0 {
		writeAnthropicError(w, http.StatusBadRequest, "messages must include at least one non-empty message", "invalid_request_error")
		return nil
	}
	if s.cfg.Debug {
		log.Printf("[anthropic] model=%s/%s tools=%d msgs=%d stream=false", providerID, modelID, len(req.Tools), len(req.Messages))
	}

	content, toolCalls, usage, err := s.runAnthropicPrompt(ctx, providerID, modelID, system, parts)
	if err != nil {
		return err
	}

	var blocks []map[string]any
	stop := "end_turn"
	if len(toolCalls) > 0 {
		blocks = toolUseBlocks(toolCalls)
		stop = "tool_use"
	} else {
		blocks = []map[string]any{{"type": "text", "text": content}}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":            fmt.Sprintf("msg_%d", time.Now().UnixMilli()),
		"type":          "message",
		"role":          "assistant",
		"model":         s.echoModel(req.Model),
		"content":       blocks,
		"stop_reason":   stop,
		"stop_sequence": nil,
		"usage": map[string]int{
			"input_tokens":  usage.PromptTokens,
			"output_tokens": usage.CompletionTokens,
		},
	})
	return nil
}

func (s *Server) messagesStream(ctx context.Context, w http.ResponseWriter, req anthropicRequest) error {
	providerID, modelID := s.anthropicModelRef()
	parts := buildPartsAnthropic(req.Messages)
	system := enrichSystemAnthropic(anthropicText(req.System), req.Tools)
	if len(parts) == 0 {
		writeAnthropicError(w, http.StatusBadRequest, "messages must include at least one non-empty message", "invalid_request_error")
		return nil
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		return fmt.Errorf("streaming not supported")
	}
	if s.cfg.Debug {
		log.Printf("[anthropic] model=%s/%s tools=%d msgs=%d stream=true", providerID, modelID, len(req.Tools), len(req.Messages))
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	msgID := fmt.Sprintf("msg_%d", time.Now().UnixMilli())
	writeAnthropicEvent(w, flusher, "message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            msgID,
			"type":          "message",
			"role":          "assistant",
			"model":         s.echoModel(req.Model),
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage":         map[string]int{"input_tokens": 0, "output_tokens": 0},
		},
	})

	// Tool-call detection needs the full output, so we buffer the whole
	// generation and keep the connection warm with pings meanwhile.
	type result struct {
		content   string
		toolCalls []toolCall
		usage     opencode.TokenUsage
		err       error
	}
	resCh := make(chan result, 1)
	go func() {
		c, tc, u, e := s.runAnthropicPrompt(ctx, providerID, modelID, system, parts)
		resCh <- result{c, tc, u, e}
	}()

	ping := time.NewTicker(10 * time.Second)
	defer ping.Stop()
	var res result
	for waiting := true; waiting; {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ping.C:
			writeAnthropicEvent(w, flusher, "ping", map[string]any{"type": "ping"})
		case res = <-resCh:
			waiting = false
		}
	}
	if res.err != nil {
		// Stream has already started; surface the error as an SSE error event.
		writeAnthropicEvent(w, flusher, "error", map[string]any{
			"type":  "error",
			"error": map[string]string{"type": "api_error", "message": res.err.Error()},
		})
		return nil
	}

	idx := 0
	stop := "end_turn"
	if len(res.toolCalls) > 0 {
		stop = "tool_use"
		for _, blk := range toolUseBlocks(res.toolCalls) {
			args := "{}"
			if b, err := json.Marshal(blk["input"]); err == nil {
				args = string(b)
			}
			writeAnthropicEvent(w, flusher, "content_block_start", map[string]any{
				"type":  "content_block_start",
				"index": idx,
				"content_block": map[string]any{
					"type": "tool_use", "id": blk["id"], "name": blk["name"], "input": map[string]any{},
				},
			})
			writeAnthropicEvent(w, flusher, "content_block_delta", map[string]any{
				"type": "content_block_delta", "index": idx,
				"delta": map[string]any{"type": "input_json_delta", "partial_json": args},
			})
			writeAnthropicEvent(w, flusher, "content_block_stop", map[string]any{
				"type": "content_block_stop", "index": idx,
			})
			idx++
		}
	} else {
		writeAnthropicEvent(w, flusher, "content_block_start", map[string]any{
			"type": "content_block_start", "index": idx,
			"content_block": map[string]any{"type": "text", "text": ""},
		})
		if res.content != "" {
			writeAnthropicEvent(w, flusher, "content_block_delta", map[string]any{
				"type": "content_block_delta", "index": idx,
				"delta": map[string]any{"type": "text_delta", "text": res.content},
			})
		}
		writeAnthropicEvent(w, flusher, "content_block_stop", map[string]any{
			"type": "content_block_stop", "index": idx,
		})
		idx++
	}

	writeAnthropicEvent(w, flusher, "message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil},
		"usage": map[string]int{"output_tokens": res.usage.CompletionTokens},
	})
	writeAnthropicEvent(w, flusher, "message_stop", map[string]any{"type": "message_stop"})
	return nil
}

// handleCountTokens returns a rough char/4 estimate so clients that pre-flight
// token counts get a usable answer without a backend round-trip.
func (s *Server) handleCountTokens(w http.ResponseWriter, r *http.Request) {
	var req anthropicRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid json: "+err.Error(), "invalid_request_error")
		return
	}
	var chars int
	chars += len(anthropicText(req.System))
	for _, m := range req.Messages {
		chars += len(anthropicText(m.Content))
	}
	for _, t := range req.Tools {
		b, _ := json.Marshal(t.InputSchema)
		chars += len(t.Name) + len(t.Description) + len(b)
	}
	writeJSON(w, http.StatusOK, map[string]any{"input_tokens": (chars / 4) + 1})
}

func (s *Server) echoModel(requested string) string {
	if strings.TrimSpace(requested) != "" {
		return requested
	}
	return s.cfg.AnthropicModel
}

func writeAnthropicEvent(w http.ResponseWriter, flusher http.Flusher, event string, payload any) {
	b, _ := json.Marshal(payload)
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
	flusher.Flush()
}

func writeAnthropicError(w http.ResponseWriter, status int, message, errType string) {
	writeJSON(w, status, map[string]any{
		"type":  "error",
		"error": map[string]string{"type": errType, "message": message},
	})
}
