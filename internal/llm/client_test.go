package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestUsageCachedTokens 验证 CachedTokens 兼容 DeepSeek 与 OpenAI 两种缓存字段（示范用例）
func TestUsageCachedTokens(t *testing.T) {
	u1 := Usage{PromptCacheHitTokens: 120}
	if got := u1.CachedTokens(); got != 120 {
		t.Fatalf("DeepSeek 缓存字段解析错误: got=%d, want=120", got)
	}

	u2 := Usage{PromptTokensDetails: &PromptTokensDetails{CachedTokens: 80}}
	if got := u2.CachedTokens(); got != 80 {
		t.Fatalf("OpenAI 缓存字段解析错误: got=%d, want=80", got)
	}

	u3 := Usage{}
	if got := u3.CachedTokens(); got != 0 {
		t.Fatalf("空 Usage 应返回 0: got=%d", got)
	}
}

// TestOpenAIClientLargeSSELine 验证扩大 bufio.Scanner 缓冲后，超过 64KB 的单条 SSE 行不会报错（示范用例）
func TestOpenAIClientLargeSSELine(t *testing.T) {
	largeText := strings.Repeat("a", 100*1024) // 100KB，超过默认 64KB 上限
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", largeText)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	client := NewOpenAIClient("test-key", srv.URL, "test-model")
	msg, _, err := client.ChatStream(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, nil)
	if err != nil {
		t.Fatalf("超长 SSE 行解析失败: %v", err)
	}
	if len(msg.Content) != len(largeText) {
		t.Fatalf("返回长度不匹配: got=%d, want=%d", len(msg.Content), len(largeText))
	}
}

// TestOpenAIClientRetrySuccess 模拟上游前两次返回 429/500、第三次返回 200，验证指数退避重试能自动恢复。
func TestOpenAIClientRetrySuccess(t *testing.T) {
	var attempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, "rate limited")
			return
		}
		if n == 2 {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, "server error")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"重试成功\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	client := NewOpenAIClient("test-key", srv.URL, "test-model")
	client.RetryBaseDelay = 10 * time.Millisecond

	msg, usage, err := client.ChatStream(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, nil)
	if err != nil {
		t.Fatalf("重试后应成功，got err=%v", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("请求次数应为 3，got=%d", got)
	}
	if msg.Content != "重试成功" {
		t.Fatalf("返回内容不匹配: got=%q, want=%q", msg.Content, "重试成功")
	}
	if usage.TotalTokens != 15 {
		t.Fatalf("Usage.TotalTokens 应为 15，got=%d", usage.TotalTokens)
	}
}

// TestOpenAIClientSSEWithoutSpace 验证兼容网关发送不带空格的 "data:{...}" SSE 帧时可正常解析。
func TestOpenAIClientSSEWithoutSpace(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data:{\"choices\":[{\"delta\":{\"content\":\"hello \"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"world\"}}]}\n\n")
		fmt.Fprint(w, "data:[DONE]\n\n")
	}))
	defer srv.Close()

	client := NewOpenAIClient("test-key", srv.URL, "test-model")
	msg, _, err := client.ChatStream(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, nil)
	if err != nil {
		t.Fatalf("无空格 SSE 帧解析失败: %v", err)
	}
	if msg.Content != "hello world" {
		t.Fatalf("返回内容不匹配: got=%q, want=%q", msg.Content, "hello world")
	}
}
