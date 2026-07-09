package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"opencode-proxy-server/internal/config"
	"opencode-proxy-server/internal/metrics"
	"opencode-proxy-server/internal/middleware"
	"opencode-proxy-server/internal/opencode"
)

const toolGuard = "OpenAI API proxy mode. Tools are disabled. Do NOT call tools, spawn subagents, delegate tasks, read files, or search the web. Answer directly from the conversation and general knowledge in plain text."

const Version = "0.3.0"

type Server struct {
	cfg     config.Config
	client  *opencode.Client
	queue   *requestQueue
	metrics *metrics.Collector
}

func New(cfg config.Config) *Server {
	timeout := time.Duration(cfg.RequestTimeoutSecs) * time.Second
	return &Server{
		cfg:     cfg,
		client:  opencode.NewClient(cfg.OpencodeServerURL, cfg.WorkspaceDirectory, timeout),
		queue:   newRequestQueue(cfg.MaxConcurrent),
		metrics: metrics.New(),
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /ready", s.handleReady)
	if s.cfg.EnableMetrics {
		mux.HandleFunc("GET /metrics", s.handleMetrics)
	}
	mux.HandleFunc("GET /v1/models", s.withAuth(s.handleModels, false))
	mux.HandleFunc("POST /v1/chat/completions", s.withAuth(s.handleChatCompletions, false))

	// Anthropic Messages API surface (Claude Code / Anthropic SDKs).
	mux.HandleFunc("POST /v1/messages", s.withAuth(s.handleMessages, true))
	mux.HandleFunc("POST /v1/messages/count_tokens", s.withAuth(s.handleCountTokens, true))

	var chain []func(http.Handler) http.Handler
	chain = append(chain, middleware.CORS(s.cfg.CorsOrigins))
	chain = append(chain, middleware.MaxBytes(int64(s.cfg.MaxBodyBytes)))
	chain = append(chain, middleware.Recovery, middleware.RequestID, middleware.AccessLog)
	return middleware.Chain(mux, chain...)
}

// authorized accepts Authorization: Bearer <API_KEY> or x-api-key: <API_KEY>
// so OpenAI and Anthropic clients can share the same configured secret.
func (s *Server) authorized(r *http.Request) bool {
	if s.cfg.APIKey == "" {
		return true
	}
	if r.Header.Get("Authorization") == "Bearer "+s.cfg.APIKey {
		return true
	}
	return r.Header.Get("x-api-key") == s.cfg.APIKey
}

func (s *Server) withAuth(next http.HandlerFunc, anthropic bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r) {
			if anthropic {
				writeAnthropicError(w, http.StatusUnauthorized, "Unauthorized", "authentication_error")
			} else {
				writeOpenAIError(w, http.StatusUnauthorized, "Unauthorized", "invalid_request_error", "unauthorized")
			}
			return
		}
		next(w, r)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": Version,
		"backend": s.cfg.OpencodeServerURL,
	})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	err := s.client.Health(r.Context())
	if err != nil {
		s.metrics.IncBackend()
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status":  "not_ready",
			"version": Version,
			"backend": s.cfg.OpencodeServerURL,
			"error":   err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ready",
		"version":   Version,
		"backend":   s.cfg.OpencodeServerURL,
		"workspace": s.cfg.WorkspaceDirectory,
		"agent":     s.cfg.OpencodeAgent,
		"tools":     !s.cfg.DisableTools,
	})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	b, err := s.metrics.JSON()
	if err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, err.Error(), "server_error", "metrics_error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	s.metrics.IncRequests()
	providers, err := s.client.Providers(r.Context())
	if err != nil {
		s.metrics.IncBackend()
		log.Printf("[req=%s] providers error: %v", middleware.RequestIDFrom(r.Context()), err)
		writeJSON(w, http.StatusOK, openAIModels([]openAIModel{{
			ID: "zai-coding-plan/glm-5.2", Object: "model", OwnedBy: "zai-coding-plan",
		}}))
		s.metrics.IncOK()
		return
	}
	models := make([]openAIModel, 0)
	for _, p := range providers.Providers {
		for modelID, m := range p.Models {
			name := m.Name
			if name == "" {
				name = modelID
			}
			models = append(models, openAIModel{
				ID:      p.ID + "/" + modelID,
				Object:  "model",
				OwnedBy: p.ID,
				Name:    name,
			})
		}
	}
	writeJSON(w, http.StatusOK, openAIModels(models))
	s.metrics.IncOK()
}

type chatRequest struct {
	Model          string          `json:"model"`
	Messages       []chatMessage   `json:"messages"`
	Stream         bool            `json:"stream"`
	ResponseFormat *responseFormat `json:"response_format"`
	Tools          []toolDef       `json:"tools"`
	ToolChoice     any             `json:"tool_choice"`
}

type chatMessage struct {
	Role       string     `json:"role"`
	Content    any        `json:"content"`
	Name       string     `json:"name"`
	ToolCalls  []toolCall `json:"tool_calls"`
	ToolCallID string     `json:"tool_call_id"`
}

type openAIModel struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	OwnedBy string `json:"owned_by"`
	Name    string `json:"name,omitempty"`
}

func openAIModels(models []openAIModel) map[string]any {
	return map[string]any{"object": "list", "data": models}
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	s.metrics.IncRequests()
	s.metrics.IncChat()

	var req chatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.metrics.IncError()
		writeOpenAIError(w, http.StatusBadRequest, "invalid json: "+err.Error(), "invalid_request_error", "invalid_json")
		return
	}
	if len(req.Messages) == 0 {
		s.metrics.IncError()
		writeOpenAIError(w, http.StatusBadRequest, "messages array is required", "invalid_request_error", "missing_messages")
		return
	}

	start := time.Now()
	queueWait := time.Duration(0)
	timeout := time.Duration(s.cfg.RequestTimeoutSecs) * time.Second

	err := s.queue.run(r.Context(), timeout, &queueWait, func(ctx context.Context) error {
		if req.Stream {
			return s.completeStream(ctx, w, req)
		}
		return s.completeJSON(ctx, w, req)
	})
	s.metrics.AddQueueWait(queueWait)
	s.metrics.AddLatency(time.Since(start))

	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		s.metrics.IncError()
		status := http.StatusInternalServerError
		errType := "server_error"
		code := "backend_error"
		if strings.Contains(err.Error(), "timeout") {
			status = http.StatusGatewayTimeout
			errType = "timeout_error"
			code = "request_timeout"
		}
		if !req.Stream {
			writeOpenAIError(w, status, err.Error(), errType, code)
		}
		return
	}
	s.metrics.IncOK()
}

func (s *Server) completeJSON(ctx context.Context, w http.ResponseWriter, req chatRequest) error {
	providerID, modelID := splitModel(req.Model)
	parts, system := buildParts(req.Messages)
	disableTools := s.cfg.DisableTools
	system = enrichSystem(system, req, disableTools)
	if len(parts) == 0 {
		writeOpenAIError(w, http.StatusBadRequest, "messages must include at least one non-system text message", "invalid_request_error", "empty_messages")
		return nil
	}

	if s.cfg.Debug {
		log.Printf("[proxy] model=%s/%s tools=%d json=%v", providerID, modelID, len(req.Tools), req.ResponseFormat != nil)
	}

	session, err := s.client.CreateSession(ctx, "openai-proxy")
	if err != nil {
		s.metrics.IncBackend()
		return err
	}
	defer s.client.DeleteSession(context.Background(), session.ID)

	msg, err := s.client.Prompt(ctx, session.ID, s.promptRequest(providerID, modelID, system, parts, disableTools))
	if err != nil {
		s.metrics.IncBackend()
		return err
	}

	usage := msg.Usage()
	content, reasoning := opencode.ExtractText(msg)
	if looksIncomplete(content) {
		if err := s.client.WaitForIdle(ctx, session.ID, 500*time.Millisecond); err != nil {
			return err
		}
		cont, err := s.client.Prompt(ctx, session.ID, s.promptRequest(providerID, modelID, system, []opencode.MessagePart{
			{Type: "text", Text: "Continue and finish your previous answer. Deliver the complete final document now."},
		}, disableTools))
		if err == nil {
			usage = mergeUsage(usage, cont.Usage())
			if c, r := opencode.ExtractText(cont); c != "" {
				content = c
				reasoning = r
			}
		}
	}

	parsed, toolCalls, _ := parseAssistantOutput(content)
	if parsed != "" {
		content = parsed
	}
	reasoning = stripFunctionCalls(reasoning, disableTools)
	s.metrics.AddTokens(usage.PromptTokens, usage.CompletionTokens)

	writeJSON(w, http.StatusOK, map[string]any{
		"id":      fmt.Sprintf("chatcmpl-%d", time.Now().UnixMilli()),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   providerID + "/" + modelID,
		"choices": []map[string]any{{
			"index":         0,
			"message":       assistantMessage(content, reasoning, toolCalls),
			"finish_reason": finishReason(toolCalls),
		}},
		"usage": usageMap(usage),
	})
	return nil
}

func (s *Server) completeStream(ctx context.Context, w http.ResponseWriter, req chatRequest) error {
	providerID, modelID := splitModel(req.Model)
	parts, system := buildParts(req.Messages)
	disableTools := s.cfg.DisableTools
	system = enrichSystem(system, req, disableTools)
	if len(parts) == 0 {
		writeOpenAIError(w, http.StatusBadRequest, "messages must include at least one non-system text message", "invalid_request_error", "empty_messages")
		return nil
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		return fmt.Errorf("streaming not supported")
	}

	session, err := s.client.CreateSession(ctx, "openai-proxy")
	if err != nil {
		s.metrics.IncBackend()
		return err
	}
	defer s.client.DeleteSession(context.Background(), session.ID)

	events, errs := s.client.StreamEvents(ctx)
	id := fmt.Sprintf("chatcmpl-%d", time.Now().UnixMilli())
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	promptBody := s.promptRequest(providerID, modelID, system, parts, disableTools)

	done := make(chan struct{})
	var content, reasoning strings.Builder

	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case err := <-errs:
				if err != nil && s.cfg.Debug {
					log.Printf("[proxy] event stream error: %v", err)
				}
				return
			case evt, ok := <-events:
				if !ok {
					return
				}
				if evt.Properties.Part.SessionID != "" && evt.Properties.Part.SessionID != session.ID {
					continue
				}
				switch evt.Type {
				case "message.part.updated":
					delta := evt.Properties.Delta
					if delta == "" {
						continue
					}
					isReasoning := evt.Properties.Part.Type == "reasoning"
					if isReasoning {
						reasoning.WriteString(delta)
					} else {
						content.WriteString(delta)
					}
					s.writeChunk(w, flusher, id, providerID+"/"+modelID, delta, isReasoning)
				case "message.updated":
					if evt.Properties.Info.SessionID == session.ID && evt.Properties.Info.Finish == "stop" {
						return
					}
				}
			}
		}
	}()

	if err := s.client.PromptAsync(ctx, session.ID, promptBody); err != nil {
		s.metrics.IncBackend()
		return err
	}

	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Duration(s.cfg.RequestTimeoutSecs) * time.Second):
		return fmt.Errorf("request timeout after %ds", s.cfg.RequestTimeoutSecs)
	}

	if content.Len() == 0 && reasoning.Len() == 0 {
		if err := s.client.WaitForIdle(ctx, session.ID, 500*time.Millisecond); err != nil {
			return err
		}
		msg, err := s.client.Prompt(ctx, session.ID, promptBody)
		if err != nil {
			s.metrics.IncBackend()
			return err
		}
		s.metrics.AddTokens(msg.Usage().PromptTokens, msg.Usage().CompletionTokens)
		c, r := opencode.ExtractText(msg)
		if c != "" {
			s.writeChunk(w, flusher, id, providerID+"/"+modelID, c, false)
		}
		if r != "" {
			s.writeChunk(w, flusher, id, providerID+"/"+modelID, r, true)
		}
	}

	fmt.Fprintf(w, "data: %s\n\n", `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
	fmt.Fprintf(w, "data: [DONE]\n\n")
	flusher.Flush()
	return nil
}

func (s *Server) writeChunk(w http.ResponseWriter, flusher http.Flusher, id, model, delta string, reasoning bool) {
	chunk := map[string]any{
		"id": id, "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": model,
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": nil}},
	}
	deltaMap := chunk["choices"].([]map[string]any)[0]["delta"].(map[string]any)
	if reasoning {
		deltaMap["reasoning_content"] = delta
	} else {
		deltaMap["content"] = delta
	}
	b, _ := json.Marshal(chunk)
	fmt.Fprintf(w, "data: %s\n\n", b)
	flusher.Flush()
}

type requestQueue struct {
	sem chan struct{}
}

func newRequestQueue(maxConcurrent int) *requestQueue {
	if maxConcurrent < 1 {
		maxConcurrent = 1
	}
	return &requestQueue{sem: make(chan struct{}, maxConcurrent)}
}

func (q *requestQueue) run(ctx context.Context, timeout time.Duration, queueWait *time.Duration, fn func(context.Context) error) error {
	waitStart := time.Now()
	select {
	case q.sem <- struct{}{}:
		*queueWait = time.Since(waitStart)
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-q.sem }()

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return fn(runCtx)
}

func (s *Server) promptRequest(providerID, modelID, system string, parts []opencode.MessagePart, disableTools bool) opencode.PromptRequest {
	body := opencode.PromptRequest{
		Model:  opencode.ModelRef{ProviderID: providerID, ModelID: modelID},
		System: system,
		Parts:  parts,
	}
	if agent := strings.TrimSpace(s.cfg.OpencodeAgent); agent != "" {
		body.Agent = agent
	}
	if disableTools {
		body.Tools = map[string]bool{"*": false}
	}
	return body
}

func splitModel(model string) (providerID, modelID string) {
	model = strings.TrimSpace(model)
	if model == "" {
		return "zai-coding-plan", "glm-5.2"
	}
	parts := strings.SplitN(model, "/", 2)
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return "zai-coding-plan", parts[0]
}

func normalizeContent(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, item := range v {
			if s, ok := item.(string); ok {
				b.WriteString(s)
				continue
			}
			if m, ok := item.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					b.WriteString(t)
				}
			}
		}
		return b.String()
	case map[string]any:
		if t, ok := v["text"].(string); ok {
			return t
		}
	}
	return fmt.Sprint(content)
}

func stripFunctionCalls(text string, disable bool) string {
	if !disable || text == "" {
		return text
	}
	for {
		start := strings.Index(text, "<function_calls>")
		if start == -1 {
			break
		}
		end := strings.Index(text[start:], "</function_calls>")
		if end == -1 {
			text = text[:start]
			break
		}
		text = text[:start] + text[start+end+len("</function_calls>"):]
	}
	return strings.TrimSpace(text)
}

func looksIncomplete(text string) bool {
	lower := strings.ToLower(text)
	if len(text) >= 500 {
		return false
	}
	for _, m := range []string{"i'll wait", "i will wait", "running in parallel", "subagent"} {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
