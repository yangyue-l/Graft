package agent

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/yangyue-l/Graft/internal/llm"
	"github.com/yangyue-l/Graft/internal/store"
	"github.com/yangyue-l/Graft/internal/tools"
	"github.com/yangyue-l/Graft/internal/ui"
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
	confirmQueue  []ui.ConfirmResult
	confirmCalls  int
}

func (m *mockUI) ReadInput() (string, bool)    { return "", false }
func (m *mockUI) PrintAssistantPrefix()        {}
func (m *mockUI) PrintText(string)             {}
func (m *mockUI) PrintNewline()                {}
func (m *mockUI) PrintToolCall(string, string) {}
func (m *mockUI) Confirm(string) ui.ConfirmResult {
	m.confirmCalls++
	if len(m.confirmQueue) > 0 {
		res := m.confirmQueue[0]
		m.confirmQueue = m.confirmQueue[1:]
		return res
	}
	return m.confirmResult
}
func (m *mockUI) PrintInfo(string)                        {}
func (m *mockUI) PrintError(error)                        {}
func (m *mockUI) PrintUsage(llm.Usage, llm.Usage)         {}

// delayReadTool 实现 tools.Tool 接口的自定义只读测试工具，通过可控耗时验证并发调度与保序回填
type delayReadTool struct {
	name   string
	delay  time.Duration
	output string
	err    error
}

func (d delayReadTool) Name() string        { return d.name }
func (d delayReadTool) Description() string { return "测试用只读延迟工具" }
func (d delayReadTool) Parameters() any     { return map[string]any{"type": "object"} }
func (d delayReadTool) NeedsConfirm() bool  { return false }
func (d delayReadTool) Execute(ctx context.Context, _ string) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(d.delay):
		return d.output, d.err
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

// confirmMockTool 实现需要人工确认的高危测试工具
type confirmMockTool struct {
	name   string
	output string
}

func (c confirmMockTool) Name() string                               { return c.name }
func (c confirmMockTool) Description() string                        { return "测试用高危工具" }
func (c confirmMockTool) Parameters() any                            { return map[string]any{"type": "object"} }
func (c confirmMockTool) NeedsConfirm() bool                         { return true }
func (c confirmMockTool) Execute(_ context.Context, _ string) (string, error) { return c.output, nil }

// TestAgentConfirmAutoApprovePerTool 验证选择 ConfirmAlways 后仅对该工具自动放行，其他高危工具仍需确认
func TestAgentConfirmAutoApprovePerTool(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(confirmMockTool{name: "edit_mock", output: "edited"})
	reg.Register(confirmMockTool{name: "exec_mock", output: "executed"})

	provider := &mockProvider{
		replies: []mockReply{
			{
				msg: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{
						{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: "edit_mock", Arguments: "{}"}},
						{ID: "c2", Type: "function", Function: llm.ToolCallFunction{Name: "edit_mock", Arguments: "{}"}},
						{ID: "c3", Type: "function", Function: llm.ToolCallFunction{Name: "exec_mock", Arguments: "{}"}},
					},
				},
			},
			{
				msg: llm.Message{Role: "assistant", Content: "处理完成"},
			},
		},
	}

	mui := &mockUI{
		confirmQueue: []ui.ConfirmResult{
			ui.ConfirmAlways, // 第一次 edit_mock 选 a -> 后续 edit_mock 自动放行
			ui.ConfirmDeny,   // exec_mock 仍需弹窗确认 -> 拒绝
		},
	}
	ag := New(provider, reg, mui)

	if err := ag.RunTurn(context.Background(), "执行多次高危操作"); err != nil {
		t.Fatalf("RunTurn 不应报错: %v", err)
	}
	if mui.confirmCalls != 2 {
		t.Fatalf("应仅弹窗确认 2 次（第 2 次 edit_mock 自动放行），got=%d", mui.confirmCalls)
	}
	// messages: system(0), user(1), assistant(2), tool-c1(3), tool-c2(4), tool-c3(5), assistant(6)
	if ag.messages[3].Content != "edited" || ag.messages[4].Content != "edited" {
		t.Fatalf("edit_mock 两次调用均应成功执行: c1=%q, c2=%q", ag.messages[3].Content, ag.messages[4].Content)
	}
	if ag.messages[5].Content != "用户拒绝了本次操作" {
		t.Fatalf("exec_mock 应被拒绝，got=%q", ag.messages[5].Content)
	}
}

// TestAgentPersistenceResumeAndCompact 验证 Agent 绑定 SQLite 后的消息落盘、工具 Trace、会话恢复与软压缩同步。
func TestAgentPersistenceResumeAndCompact(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "graft.db"))
	if err != nil {
		t.Fatalf("store.Open 失败: %v", err)
	}
	defer st.Close()

	const sid = "sess-test-1"
	if err := st.CreateSession(sid, "", "mock-model"); err != nil {
		t.Fatalf("CreateSession 失败: %v", err)
	}

	reg := tools.NewRegistry()
	reg.Register(delayReadTool{name: "read_mock", delay: 5 * time.Millisecond, output: "hello world"})

	provider1 := &mockProvider{
		replies: []mockReply{
			{
				msg: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{
						{ID: "tc-1", Type: "function", Function: llm.ToolCallFunction{Name: "read_mock", Arguments: `{}`}},
					},
				},
				usage: llm.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120, PromptCacheHitTokens: 40},
			},
			{
				msg:   llm.Message{Role: "assistant", Content: "读取结果是 hello world"},
				usage: llm.Usage{PromptTokens: 150, CompletionTokens: 30, TotalTokens: 180, PromptCacheHitTokens: 80},
			},
		},
	}

	ag1 := New(provider1, reg, &mockUI{})
	ag1.SetStore(st, sid)

	if err := ag1.RunTurn(context.Background(), "帮我读一下测试内容"); err != nil {
		t.Fatalf("RunTurn 失败: %v", err)
	}

	// 验证会话标题、工具 Trace 与账单均已落盘
	summary, err := st.GetSession(sid)
	if err != nil {
		t.Fatalf("GetSession 失败: %v", err)
	}
	if summary.Title != "帮我读一下测试内容" {
		t.Fatalf("会话标题未自动写入: got=%q", summary.Title)
	}
	stats, err := st.GetToolStats(sid)
	if err != nil || len(stats) != 1 || stats[0].ToolName != "read_mock" || stats[0].CallCount != 1 {
		t.Fatalf("工具调用 Trace 未正确落盘: stats=%+v, err=%v", stats, err)
	}

	// 用全新 Agent 恢复会话，验证上下文与累计 Usage 一致
	provider2 := &mockProvider{
		replies: []mockReply{
			{
				msg:   llm.Message{Role: "assistant", Content: "摘要：已读取 hello world"},
				usage: llm.Usage{PromptTokens: 50, CompletionTokens: 10, TotalTokens: 60},
			},
		},
	}
	ag2 := New(provider2, reg, &mockUI{})
	if err := ag2.RestoreSession(st, sid); err != nil {
		t.Fatalf("RestoreSession 失败: %v", err)
	}
	if len(ag2.messages) != len(ag1.messages) {
		t.Fatalf("恢复后的消息条数应为 %d，got=%d", len(ag1.messages), len(ag2.messages))
	}
	if ag2.TotalUsage().TotalTokens != 300 || ag2.TotalUsage().CachedTokens() != 120 {
		t.Fatalf("恢复后的 Token 账单不正确: %+v", ag2.TotalUsage())
	}

	// 执行 Compact，验证软压缩已同步落盘
	if err := ag2.Compact(context.Background()); err != nil {
		t.Fatalf("Compact 失败: %v", err)
	}
	activeAfterCompact, err := st.LoadActiveMessages(sid)
	if err != nil {
		t.Fatalf("LoadActiveMessages 失败: %v", err)
	}
	if len(activeAfterCompact) != 2 {
		t.Fatalf("压缩后活跃消息应为 2 条 (system+summary)，got=%d", len(activeAfterCompact))
	}
}

// TestAgentSetMaxSteps 验证 SetMaxSteps 对正数生效、忽略非正数，并实际控制循环上限。
func TestAgentSetMaxSteps(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(delayReadTool{name: "ping", output: "pong"})

	provider := &mockProvider{
		replies: []mockReply{
			{
				msg: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{
						{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: "ping", Arguments: "{}"}},
					},
				},
			},
			{
				msg: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{
						{ID: "c2", Type: "function", Function: llm.ToolCallFunction{Name: "ping", Arguments: "{}"}},
					},
				},
			},
			{
				msg: llm.Message{Role: "assistant", Content: "不应执行到第 3 步"},
			},
		},
	}

	ag := New(provider, reg, &mockUI{})
	ag.SetMaxSteps(2)
	ag.SetMaxSteps(0)  // 非法值应被忽略
	ag.SetMaxSteps(-5) // 非法值应被忽略

	err := ag.RunTurn(context.Background(), "循环测试")
	if !errors.Is(err, ErrMaxStepsReached) {
		t.Fatalf("达到最大步数时应返回 ErrMaxStepsReached，got=%v", err)
	}
	if provider.idx != 2 {
		t.Fatalf("应精确受限于 maxSteps=2，实际调用 LLM %d 次", provider.idx)
	}
}

// TestAgentSetAutoApproveAll 验证全局自动放行开启后，高危工具执行无需触发交互式确认。
func TestAgentSetAutoApproveAll(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(confirmMockTool{name: "danger_op", output: "ok"})

	provider := &mockProvider{
		replies: []mockReply{
			{
				msg: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{
						{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: "danger_op", Arguments: `{}`}},
					},
				},
			},
			{
				msg: llm.Message{Role: "assistant", Content: "已完成高危操作"},
			},
		},
	}
	fakeUI := &mockUI{confirmResult: ui.ConfirmDeny}

	ag := New(provider, reg, fakeUI)
	ag.SetAutoApproveAll(true)

	if err := ag.RunTurn(context.Background(), "自动放行测试"); err != nil {
		t.Fatalf("RunTurn 失败: %v", err)
	}
	if fakeUI.confirmCalls != 0 {
		t.Fatalf("开启 autoApproveAll 后不应调用 ui.Confirm，实际调用 %d 次", fakeUI.confirmCalls)
	}
}

// TestAgentToolTraceErrorRecording 验证 Agent 直接依据 Tool.Execute 返回的 error 与用户拒绝状态准确记录 tool_traces.is_error。
func TestAgentToolTraceErrorRecording(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "graft.db"))
	if err != nil {
		t.Fatalf("store.Open 失败: %v", err)
	}
	defer st.Close()

	const sid = "sess-trace-err"
	if err := st.CreateSession(sid, "", "mock-model"); err != nil {
		t.Fatalf("CreateSession 失败: %v", err)
	}

	reg := tools.NewRegistry()
	reg.Register(delayReadTool{name: "ok_empty", output: "未找到匹配的文件"})
	reg.Register(delayReadTool{name: "fail_tool", err: errors.New("参数不合法")})
	reg.Register(confirmMockTool{name: "deny_tool", output: "should not run"})

	provider := &mockProvider{
		replies: []mockReply{
			{
				msg: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{
						{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: "ok_empty", Arguments: "{}"}},
						{ID: "c2", Type: "function", Function: llm.ToolCallFunction{Name: "fail_tool", Arguments: "{}"}},
						{ID: "c3", Type: "function", Function: llm.ToolCallFunction{Name: "deny_tool", Arguments: "{}"}},
						{ID: "c4", Type: "function", Function: llm.ToolCallFunction{Name: "unknown_tool", Arguments: "{}"}},
					},
				},
			},
			{
				msg: llm.Message{Role: "assistant", Content: "完成"},
			},
		},
	}

	ag := New(provider, reg, &mockUI{confirmResult: ui.ConfirmDeny})
	ag.SetStore(st, sid)

	if err := ag.RunTurn(context.Background(), "测试错误追踪"); err != nil {
		t.Fatalf("RunTurn 失败: %v", err)
	}

	stats, err := st.GetToolStats(sid)
	if err != nil {
		t.Fatalf("GetToolStats 失败: %v", err)
	}
	errByTool := make(map[string]int, len(stats))
	for _, s := range stats {
		errByTool[s.ToolName] = s.ErrorCount
	}
	if errByTool["ok_empty"] != 0 {
		t.Fatalf("正常空结果不应记为错误，got=%d", errByTool["ok_empty"])
	}
	for _, name := range []string{"fail_tool", "deny_tool", "unknown_tool"} {
		if errByTool[name] != 1 {
			t.Fatalf("工具 %s 应记录 1 次错误，got=%d (all=%+v)", name, errByTool[name], stats)
		}
	}
}
