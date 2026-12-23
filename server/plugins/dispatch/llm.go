package dispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// The assistant talks with any OpenAI-compatible chat API (DeepSeek and
// Qwen both are), with tool calls.

// Message is one chat message in the API's shape.
type Message struct {
	Role       string     `json:"role"` // system, user, assistant, tool
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Tool is a function the model may call.
type Tool struct {
	Type     string      `json:"type"`
	Function FunctionDef `json:"function"`
}

type FunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// LLM answers a conversation, possibly with tool calls.
type LLM interface {
	Chat(ctx context.Context, msgs []Message, tools []Tool) (Message, error)
}

// ChatAPI is the OpenAI-compatible client, configured by the saved settings
// each time so a changed key takes effect at once.
type ChatAPI struct {
	Settings func() Settings
	HTTP     *http.Client
}

func NewChatAPI(settings func() Settings) *ChatAPI {
	return &ChatAPI{Settings: settings, HTTP: &http.Client{
		Timeout:   120 * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyFromEnvironment},
	}}
}

// ErrNotSetUp: no key yet.
type ErrNotSetUp struct{}

func (ErrNotSetUp) Error() string {
	return "调度助手还没设置好：请在主节点电脑的 rwc 设置里填写模型服务商和 API key"
}

func (c *ChatAPI) Chat(ctx context.Context, msgs []Message, tools []Tool) (Message, error) {
	s := c.Settings()
	if !s.Ready() {
		return Message{}, ErrNotSetUp{}
	}
	base, model := s.Endpoint()
	body := map[string]any{
		"model":       model,
		"messages":    msgs,
		"temperature": 0.3,
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return Message{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.APIKey)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Message{}, fmt.Errorf("连不上模型服务：%w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = truncate(string(raw), 200)
		}
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			return Message{}, fmt.Errorf("模型服务拒绝了 API key（%s）", msg)
		case http.StatusPaymentRequired:
			return Message{}, fmt.Errorf("模型服务账户余额不足（%s）", msg)
		}
		return Message{}, fmt.Errorf("模型服务返回 %d：%s", resp.StatusCode, msg)
	}
	var out struct {
		Choices []struct {
			Message Message `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 {
		return Message{}, fmt.Errorf("模型服务的回答看不懂：%s", truncate(string(raw), 200))
	}
	m := out.Choices[0].Message
	m.Role = "assistant"
	return m, nil
}
