package opencode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	baseURL   string
	directory string
	http      *http.Client
}

type Session struct {
	ID string `json:"id"`
}

type MessagePart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type MessageInfo struct {
	Role   string `json:"role"`
	Finish string `json:"finish"`
	Error  any    `json:"error"`
	Tokens struct {
		Input  int `json:"input"`
		Output int `json:"output"`
		Total  int `json:"total"`
	} `json:"tokens"`
	Time struct {
		Completed int64 `json:"completed"`
	} `json:"time"`
}

type TokenUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func (m Message) Usage() TokenUsage {
	return TokenUsage{
		PromptTokens:     m.Info.Tokens.Input,
		CompletionTokens: m.Info.Tokens.Output,
		TotalTokens:      m.Info.Tokens.Total,
	}
}

type Message struct {
	Info  MessageInfo   `json:"info"`
	Parts []MessagePart `json:"parts"`
}

type ProvidersResponse struct {
	Providers []Provider `json:"providers"`
}

type Provider struct {
	ID     string           `json:"id"`
	Name   string           `json:"name"`
	Models map[string]Model `json:"models"`
}

type Model struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type SessionStatus map[string]struct {
	Type string `json:"type"`
}

type Event struct {
	Type       string `json:"type"`
	Properties struct {
		Part struct {
			Type      string `json:"type"`
			SessionID string `json:"sessionID"`
		} `json:"part"`
		Delta string `json:"delta"`
		Info  struct {
			SessionID string `json:"sessionID"`
			Finish    string `json:"finish"`
		} `json:"info"`
	} `json:"properties"`
}

func NewClient(baseURL, directory string, timeout time.Duration) *Client {
	return &Client{
		baseURL:   strings.TrimRight(baseURL, "/"),
		directory: directory,
		http: &http.Client{
			Timeout: timeout,
		},
	}
}

func (c *Client) Health(ctx context.Context) error {
	for _, path := range []string{"/global/health", "/health"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url(path, nil), nil)
		if err != nil {
			return err
		}
		resp, err := c.http.Do(req)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
	}
	return fmt.Errorf("opencode server unhealthy at %s", c.baseURL)
}

func (c *Client) Providers(ctx context.Context) (ProvidersResponse, error) {
	var out ProvidersResponse
	if err := c.getJSON(ctx, "/config/providers", &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) CreateSession(ctx context.Context, title string) (Session, error) {
	var out Session
	if err := c.postJSON(ctx, "/session", map[string]string{"title": title}, &out); err != nil {
		return out, err
	}
	if out.ID == "" {
		return out, fmt.Errorf("session create returned empty id")
	}
	return out, nil
}

func (c *Client) DeleteSession(ctx context.Context, sessionID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.url("/session/"+sessionID, nil), nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("delete session: status %d", resp.StatusCode)
	}
	return nil
}

type PromptRequest struct {
	Agent  string `json:"agent,omitempty"`
	Model  ModelRef
	System string        `json:"system,omitempty"`
	Parts  []MessagePart `json:"parts"`
	Tools  map[string]bool `json:"tools,omitempty"`
}

type ModelRef struct {
	ProviderID string `json:"providerID"`
	ModelID    string `json:"modelID"`
}

func (c *Client) Prompt(ctx context.Context, sessionID string, body PromptRequest) (Message, error) {
	var out Message
	if err := c.postJSON(ctx, "/session/"+sessionID+"/message", body, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) PromptAsync(ctx context.Context, sessionID string, body PromptRequest) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url("/session/"+sessionID+"/prompt_async", nil), mustJSON(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return readAPIError(resp)
	}
	return nil
}

func (c *Client) SessionStatus(ctx context.Context) (SessionStatus, error) {
	var out SessionStatus
	if err := c.getJSON(ctx, "/session/status", &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) WaitForIdle(ctx context.Context, sessionID string, poll time.Duration) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		statuses, err := c.SessionStatus(ctx)
		if err != nil {
			return err
		}
		if st, ok := statuses[sessionID]; ok {
			if st.Type == "idle" {
				return nil
			}
		} else {
			return nil
		}
		time.Sleep(poll)
	}
}

func (c *Client) StreamEvents(ctx context.Context) (<-chan Event, <-chan error) {
	events := make(chan Event, 32)
	errs := make(chan error, 1)
	go func() {
		defer close(events)
		defer close(errs)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url("/event", nil), nil)
		if err != nil {
			errs <- err
			return
		}
		req.Header.Set("Accept", "text/event-stream")
		resp, err := c.http.Do(req)
		if err != nil {
			errs <- err
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			errs <- readAPIError(resp)
			return
		}
		scanner := bufio.NewScanner(resp.Body)
		var data bytes.Buffer
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				data.WriteString(strings.TrimPrefix(line, "data: "))
				continue
			}
			if line != "" || data.Len() == 0 {
				continue
			}
			var evt Event
			if err := json.Unmarshal(data.Bytes(), &evt); err == nil {
				events <- evt
			}
			data.Reset()
		}
		if err := scanner.Err(); err != nil {
			errs <- err
		}
	}()
	return events, errs
}

func (c *Client) url(path string, extra url.Values) string {
	q := url.Values{}
	q.Set("directory", c.directory)
	for k, vals := range extra {
		for _, v := range vals {
			q.Add(k, v)
		}
	}
	if strings.Contains(path, "?") {
		return c.baseURL + path + "&" + q.Encode()
	}
	return c.baseURL + path + "?" + q.Encode()
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url(path, nil), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return readAPIError(resp)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) postJSON(ctx context.Context, path string, body any, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url(path, nil), mustJSON(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return readAPIError(resp)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func mustJSON(v any) io.Reader {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return bytes.NewReader(b)
}

func readAPIError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("opencode api %s: %s", resp.Status, strings.TrimSpace(string(body)))
}

func ExtractText(msg Message) (content, reasoning string) {
	for _, part := range msg.Parts {
		switch part.Type {
		case "text":
			content += part.Text
		case "reasoning":
			reasoning += part.Text
		}
	}
	return strings.TrimSpace(content), strings.TrimSpace(reasoning)
}
