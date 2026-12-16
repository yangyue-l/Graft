package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Provider 定义大模型流式对话接口，方便未来切换厂商或做单元测试 Mock
type Provider interface {
	ChatStream(ctx context.Context, messages []Message, tools []Tool, onText func(string)) (Message, Usage, error)
}

// OpenAIClient 是兼容 OpenAI Chat Completions 协议的客户端实现
type OpenAIClient struct {
	APIKey         string
	BaseURL        string
	Model          string
	HTTP           *http.Client
	MaxRetries     int
	RetryBaseDelay time.Duration
}

// NewOpenAIClient 创建一个 OpenAI 兼容协议客户端
func NewOpenAIClient(apiKey, baseURL, model string) *OpenAIClient {
	baseURL = strings.TrimRight(baseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/v1"
	}
	if model == "" {
		model = "deepseek-chat"
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 120 * time.Second
	return &OpenAIClient{
		APIKey:         apiKey,
		BaseURL:        baseURL,
		Model:          model,
		HTTP:           &http.Client{Transport: transport},
		MaxRetries:     3,
		RetryBaseDelay: time.Second,
	}
}

// isRetryableStatus 判断 HTTP 状态码是否属于可重试的临时错误（429 限流或 5xx 服务端异常）
func isRetryableStatus(code int) bool {
	return code == http.StatusTooManyRequests || code >= 500
}

// doRequestWithRetry 发送流式对话请求，遇到 429/5xx 时按指数退避自动重试，等待期间支持 ctx 取消。
func (c *OpenAIClient) doRequestWithRetry(ctx context.Context, payload []byte) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "POST", c.BaseURL+"/chat/completions", bytes.NewReader(payload))
		if err != nil {
			return nil, fmt.Errorf("创建请求失败: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.APIKey)

		resp, err := c.HTTP.Do(req)
		if err != nil {
			return nil, fmt.Errorf("发送请求失败: %w", err)
		}
		if resp.StatusCode == http.StatusOK {
			return resp, nil
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !isRetryableStatus(resp.StatusCode) || attempt >= c.MaxRetries {
			return nil, fmt.Errorf("状态码错误 %d, 响应: %s", resp.StatusCode, string(body))
		}
		delay := c.RetryBaseDelay << attempt
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}

// ChatStream 流式调用模型，通过 onText 回调吐出文本片段，并聚合分片推送的 tool_calls 与 usage
func (c *OpenAIClient) ChatStream(ctx context.Context, messages []Message, tools []Tool, onText func(string)) (Message, Usage, error) {
	cr := &ChatRequest{
		Model:         c.Model,
		Messages:      messages,
		Tools:         tools,
		Stream:        true,
		StreamOptions: &StreamOptions{IncludeUsage: true},
	}
	bt, err := json.Marshal(cr)
	if err != nil {
		return Message{}, Usage{}, fmt.Errorf("序列化请求失败: %w", err)
	}

	resp, err := c.doRequestWithRetry(ctx, bt)
	if err != nil {
		return Message{}, Usage{}, err
	}
	defer resp.Body.Close()

	var fullReply strings.Builder
	var toolCalls []ToolCall
	var usage Usage

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk StreamResponse
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}

		if chunk.Usage != nil {
			usage = *chunk.Usage
		}

		if len(chunk.Choices) == 0 {
			continue
		}

		delta := chunk.Choices[0].Delta
		if delta.Content != "" {
			if onText != nil {
				onText(delta.Content)
			}
			fullReply.WriteString(delta.Content)
		}

		for _, tc := range delta.ToolCalls {
			for len(toolCalls) <= tc.Index {
				toolCalls = append(toolCalls, ToolCall{Type: "function"})
			}
			if tc.ID != "" {
				toolCalls[tc.Index].ID = tc.ID
			}
			if tc.Type != "" {
				toolCalls[tc.Index].Type = tc.Type
			}
			if tc.Function.Name != "" {
				toolCalls[tc.Index].Function.Name += tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				toolCalls[tc.Index].Function.Arguments += tc.Function.Arguments
			}
		}
	}
	if scanner.Err() != nil {
		return Message{}, Usage{}, scanner.Err()
	}

	return Message{
		Role:      "assistant",
		Content:   fullReply.String(),
		ToolCalls: toolCalls,
	}, usage, nil
}
