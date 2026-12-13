package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"Graft/internal/llm"
	"Graft/internal/tools"
	"Graft/internal/ui"
)

// mockReply 表示 mockProvider 单次调用的预设返回值
type mockReply struct {
	msg   llm.Message
	usage llm.Usage
	err   error
}

// mockProvider 实现 llm.Provider 接口，用于在单元测试中替代真实大模型 HTTP 请求
type mockProvider struct {
	replies      []mockReply
	idx          int
	seenMessages [][]llm.Message
}

func (m *mockProvider) ChatStream(ctx context.Context, messages []llm.Message, _ []llm.Tool, onText func(string)) (llm.Message, llm.Usage, error) {
	cp := make([]llm.Message, len(messages))
	copy(cp, messages)
	m.seenMessages = append(m.seenMessages, cp)

	if m.idx >= len(m.replies) {
		return llm.Message{}, llm.Usage{}, errors.New("mockProvider 预设回复已用完")
	}
	r := m.replies[m.idx]
	m.idx++
	if r.err != nil {
		return llm.Message{}, llm.Usage{}, r.err
	}
	if r.msg.Content != "" && onText != nil {
		onText(r.msg.Content)
	}
	return r.msg, r.usage, nil
}

// mockUI 实现 ui.UI 接口的静默测试替身，避免单测读写终端或刷屏
type mockUI struct {
	confirmResult ui.ConfirmResult
}

func (m *mockUI) ReadInput() (string, bool)               { return "", false }
func (m *mockUI) PrintAssistantPrefix()                   {}
func (m *mockUI) PrintText(string)                        {}
func (m *mockUI) PrintNewline()                           {}
func (m *mockUI) PrintToolCall(string, string)            {}
func (m *mockUI) Confirm(string) ui.ConfirmResult         { return m.confirmResult }
func (m *mockUI) PrintInfo(string)                        {}
func (m *mockUI) PrintError(error)                        {}
func (m *mockUI) PrintUsage(llm.Usage, llm.Usage)         {}

// delayReadTool 实现 tools.Tool 接口的自定义只读测试工具，通过可控耗时验证并发调度与保序回填
type delayReadTool struct {
	name   string
	delay  time.Duration
	output string
}

func (d delayReadTool) Name() string        { return d.name }
func (d delayReadTool) Description() string { return "测试用只读延迟工具" }
func (d delayReadTool) Parameters() any     { return map[string]any{"type": "object"} }
func (d delayReadTool) NeedsConfirm() bool  { return false }
func (d delayReadTool) Execute(ctx context.Context, _ string) string {
	select {
	case <-ctx.Done():
		return "canceled"
	case <-time.After(d.delay):
		return d.output
	}
}

// TestAgentRunTurnSuccess 验证正常的“模型回复 -> 累加 Usage -> 写入历史”流程（示范用例）
func TestAgentRunTurnSuccess(t *testing.T) {
	provider := &mockProvider{
		replies: []mockReply{
			{
				msg:   llm.Message{Role: "assistant", Content: "你好，我是 Graft"},
				usage: llm.Usage{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30},
			},
		},
	}
	ag := New(provider, tools.NewRegistry(), &mockUI{})

	if err := ag.RunTurn(context.Background(), "你好"); err != nil {
		t.Fatalf("RunTurn 不应报错: %v", err)
	}
	if len(ag.messages) != 3 { // system + user + assistant
		t.Fatalf("消息数应为 3，got=%d", len(ag.messages))
	}
	if ag.TotalUsage().TotalTokens != 30 {
		t.Fatalf("累计 TotalTokens 应为 30，got=%d", ag.TotalUsage().TotalTokens)
	}
}

// TestAgentRunTurnRollbackOnError 验证当 LLM 调用报错时，RunTurn 会把本轮追加的消息完整回滚
func TestAgentRunTurnRollbackOnError(t *testing.T) {
	wantErr := errors.New("模拟网络中断")
	provider := &mockProvider{
		replies: []mockReply{
			{err: wantErr},
		},
	}
	ag := New(provider, tools.NewRegistry(), &mockUI{})
	beforeLen := len(ag.messages)

	err := ag.RunTurn(context.Background(), "会失败的提问")
	if !errors.Is(err, wantErr) {
		t.Fatalf("应返回预期错误 wantErr=%v，got=%v", wantErr, err)
	}
	if len(ag.messages) != beforeLen {
		t.Fatalf("出错后消息历史应回滚到 %d 条，got=%d", beforeLen, len(ag.messages))
	}
}

// TestAgentConcurrentReadOnlyToolsPreserveOrder 验证多只读工具并发执行且严格按原顺序回填结果
func TestAgentConcurrentReadOnlyToolsPreserveOrder(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(delayReadTool{name: "slow_read", delay: 150 * time.Millisecond, output: "结果A"})
	reg.Register(delayReadTool{name: "fast_read", delay: 100 * time.Millisecond, output: "结果B"})

	provider := &mockProvider{
		replies: []mockReply{
			{
				msg: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{
						{ID: "call-1", Type: "function", Function: llm.ToolCallFunction{Name: "slow_read", Arguments: "{}"}},
						{ID: "call-2", Type: "function", Function: llm.ToolCallFunction{Name: "fast_read", Arguments: "{}"}},
					},
				},
			},
			{
				msg: llm.Message{Role: "assistant", Content: "全部读取完成"},
			},
		},
	}
	ag := New(provider, reg, &mockUI{})

	start := time.Now()
	err := ag.RunTurn(context.Background(), "同时读两个文件")
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("RunTurn 不应报错: %v", err)
	}
	if elapsed >= 230*time.Millisecond {
		t.Fatalf("并发耗时过长，可能退化为串行执行: elapsed=%v", elapsed)
	}
	if len(ag.messages) != 6 {
		t.Fatalf("消息数应为 6 (system+user+assistant+2*tool+assistant)，got=%d", len(ag.messages))
	}
	if ag.messages[3].ToolCallID != "call-1" || ag.messages[3].Content != "结果A" {
		t.Fatalf("第 1 个工具结果回填顺序错误: %+v", ag.messages[3])
	}
	if ag.messages[4].ToolCallID != "call-2" || ag.messages[4].Content != "结果B" {
		t.Fatalf("第 2 个工具结果回填顺序错误: %+v", ag.messages[4])
	}
}
