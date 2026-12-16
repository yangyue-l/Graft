package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yangyue-l/Graft/internal/llm"
	"github.com/yangyue-l/Graft/internal/tools"
	"github.com/yangyue-l/Graft/internal/ui"
)

// recordingProvider 在测试中同时记录每轮看到的 tools Schema 与 messages，并按预设回复返回。
type recordingProvider struct {
	mu           sync.Mutex
	replies      []mockReply
	idx          int
	seenTools    [][]llm.Tool
	seenMessages [][]llm.Message
}

func (p *recordingProvider) ChatStream(ctx context.Context, messages []llm.Message, toolSchemas []llm.Tool, onText func(string)) (llm.Message, llm.Usage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	msgCopy := make([]llm.Message, len(messages))
	copy(msgCopy, messages)
	p.seenMessages = append(p.seenMessages, msgCopy)

	toolCopy := make([]llm.Tool, len(toolSchemas))
	copy(toolCopy, toolSchemas)
	p.seenTools = append(p.seenTools, toolCopy)

	if p.idx >= len(p.replies) {
		return llm.Message{}, llm.Usage{}, context.Canceled
	}
	r := p.replies[p.idx]
	p.idx++
	if r.err != nil {
		return llm.Message{}, llm.Usage{}, r.err
	}
	if r.msg.Content != "" && onText != nil {
		onText(r.msg.Content)
	}
	return r.msg, r.usage, nil
}

// blockingProvider 会一直阻塞直到 ctx 结束，用于验证 Subagent 超时和父 ctx 取消传播。
type blockingProvider struct{}

func (blockingProvider) ChatStream(ctx context.Context, _ []llm.Message, _ []llm.Tool, _ func(string)) (llm.Message, llm.Usage, error) {
	<-ctx.Done()
	return llm.Message{}, llm.Usage{}, ctx.Err()
}

// TestExploreCodebaseIsolationAndReadOnly 验证主 Agent 调用 explore_codebase 时：
// 1. Subagent 真实调用只读工具读取本地文件并输出浓缩结论；
// 2. 主 Agent 仅收到浓缩结论，上下文中不包含 Subagent 内部读文件的原始源码噪音；
// 3. Subagent 看到的工具 Schema 严格限定为 4 个只读工具。
func TestExploreCodebaseIsolationAndReadOnly(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("获取当前目录失败: %v", err)
	}
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("切换临时目录失败: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	secretSource := "RAW_INTERNAL_SOURCE_LINE_SHOULD_NOT_LEAK_TO_MAIN_AGENT"
	if err := os.WriteFile(filepath.Join(tmpDir, "sample.go"), []byte("package demo\n// "+secretSource+"\n"), 0o644); err != nil {
		t.Fatalf("写入测试文件失败: %v", err)
	}

	subProvider := &recordingProvider{
		replies: []mockReply{
			{
				msg: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{
						{
							ID:   "sub-call-1",
							Type: "function",
							Function: llm.ToolCallFunction{
								Name:      "read_file",
								Arguments: `{"path":"sample.go","start_line":1,"end_line":2}`,
							},
						},
					},
				},
			},
			{
				msg: llm.Message{
					Role:    "assistant",
					Content: "浓缩结论：sample.go 定义了 package demo（第 1 行）。",
				},
			},
		},
	}

	mainProvider := &recordingProvider{
		replies: []mockReply{
			{
				msg: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{
						{
							ID:   "main-call-1",
							Type: "function",
							Function: llm.ToolCallFunction{
								Name:      "explore_codebase",
								Arguments: `{"question":"检查 sample.go 的包名","focus_path":"sample.go"}`,
							},
						},
					},
				},
			},
			{
				msg: llm.Message{
					Role:    "assistant",
					Content: "已确认包名为 demo。",
				},
			},
		},
	}

	reg := tools.NewDefaultRegistry()
	reg.Register(NewExploreCodebaseTool(subProvider))
	mainAgent := New(mainProvider, reg, &mockUI{})

	if err := mainAgent.RunTurn(context.Background(), "帮我调研一下 sample.go"); err != nil {
		t.Fatalf("主 Agent RunTurn 不应报错: %v", err)
	}

	// 验证 Subagent 只看到了 4 个只读工具
	if len(subProvider.seenTools) < 1 || len(subProvider.seenTools[0]) != 4 {
		t.Fatalf("Subagent 应仅挂载 4 个只读工具，got=%d", len(subProvider.seenTools[0]))
	}
	// 验证 focus_path 被拼进了发给 Subagent 的用户消息
	if len(subProvider.seenMessages[0]) < 2 || !strings.Contains(subProvider.seenMessages[0][1].Content, "sample.go") {
		t.Fatalf("Subagent 输入应包含 focus_path，got=%+v", subProvider.seenMessages[0])
	}
	// 验证 Subagent 内部确实读到了原始文件内容
	if len(subProvider.seenMessages) < 2 || !strings.Contains(subProvider.seenMessages[1][3].Content, secretSource) {
		t.Fatalf("Subagent 第二步应收到 read_file 的原始文件内容")
	}

	// 验证主 Agent 上下文隔离：拿到浓缩结论，但绝不泄漏 Subagent 内部的原始源码
	var toolResult string
	for _, m := range mainAgent.messages {
		if m.Role == "tool" && m.ToolCallID == "main-call-1" {
			toolResult = m.Content
		}
		if strings.Contains(m.Content, secretSource) {
			t.Fatalf("主 Agent 上下文不应包含 Subagent 内部读取的原始源码: %q", m.Content)
		}
	}
	if !strings.Contains(toolResult, "浓缩结论：sample.go 定义了 package demo") {
		t.Fatalf("主 Agent 应收到 Subagent 的浓缩结论，got=%q", toolResult)
	}
}

// TestExploreCodebaseBlocksWriteTools 验证 Subagent 尝试调用写文件/命令执行工具时会被物理拒绝。
func TestExploreCodebaseBlocksWriteTools(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("获取当前目录失败: %v", err)
	}
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("切换临时目录失败: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	if (silentUI{}).Confirm("允许吗？") != ui.ConfirmDeny {
		t.Fatalf("silentUI.Confirm 必须始终返回 ConfirmDeny")
	}

	subProvider := &recordingProvider{
		replies: []mockReply{
			{
				msg: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{
						{
							ID:   "bad-1",
							Type: "function",
							Function: llm.ToolCallFunction{
								Name:      "write_file",
								Arguments: `{"path":"hacked.txt","content":"boom"}`,
							},
						},
					},
				},
			},
			{
				msg: llm.Message{
					Role:    "assistant",
					Content: "写工具不可用，仅完成只读检查。",
				},
			},
		},
	}

	tool := NewExploreCodebaseTool(subProvider)
	got, err := tool.Execute(context.Background(), `{"question":"尝试写文件"}`)
	if err != nil {
		t.Fatalf("Execute 不应报错: %v", err)
	}
	if !strings.Contains(got, "仅完成只读检查") {
		t.Fatalf("返回结果不符合预期: %q", got)
	}
	// 确认 Subagent 收到的工具结果是“未知工具”，且磁盘上未创建文件
	if len(subProvider.seenMessages) < 2 || !strings.HasPrefix(subProvider.seenMessages[1][3].Content, "未知工具:") {
		t.Fatalf("调用 write_file 应被拒绝并返回未知工具，got=%+v", subProvider.seenMessages[1])
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "hacked.txt")); !os.IsNotExist(err) {
		t.Fatalf("只读 Subagent 不应创建 hacked.txt")
	}
}

// TestExploreCodebaseMaxStepsLimit 验证独立 maxSteps 限制生效及无文本结论时的兜底提示。
func TestExploreCodebaseMaxStepsLimit(t *testing.T) {
	loopCall := llm.Message{
		Role: "assistant",
		ToolCalls: []llm.ToolCall{
			{
				ID:       "loop-1",
				Type:     "function",
				Function: llm.ToolCallFunction{Name: "list_dir", Arguments: `{}`},
			},
		},
	}
	subProvider := &recordingProvider{
		replies: []mockReply{
			{msg: loopCall},
			{msg: loopCall},
			{msg: llm.Message{Role: "assistant", Content: "不应执行到第 3 步"}},
		},
	}

	tool := &ExploreCodebaseTool{
		provider: subProvider,
		maxSteps: 2,
		timeout:  5 * time.Second,
	}
	got, err := tool.Execute(context.Background(), `{"question":"无限探索"}`)
	if !errors.Is(err, ErrMaxStepsReached) {
		t.Fatalf("无结论达到 maxSteps 时应返回 ErrMaxStepsReached，got=%v", err)
	}
	if subProvider.idx != 2 {
		t.Fatalf("达到 maxSteps=2 后应立即停止，实际调用次数=%d", subProvider.idx)
	}
	if !strings.Contains(got, "未产出有效结论") {
		t.Fatalf("无文本结论时应返回兜底提示，got=%q", got)
	}
}

// TestExploreCodebaseTimeoutAndParentCancel 验证独立超时控制与父 Context 级联取消。
func TestExploreCodebaseTimeoutAndParentCancel(t *testing.T) {
	t.Run("独立超时触发", func(t *testing.T) {
		tool := &ExploreCodebaseTool{
			provider: blockingProvider{},
			maxSteps: 2,
			timeout:  40 * time.Millisecond,
		}
		_, err := tool.Execute(context.Background(), `{"question":"慢查询"}`)
		if err == nil || !strings.Contains(err.Error(), "探索超时") {
			t.Fatalf("超时时应返回超时错误，got=%v", err)
		}
	})

	t.Run("父Context取消传播", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		tool := &ExploreCodebaseTool{
			provider: blockingProvider{},
			maxSteps: 2,
			timeout:  5 * time.Second,
		}
		_, err := tool.Execute(ctx, `{"question":"被中断的查询"}`)
		if err == nil || err.Error() != "错误: 子 Agent 探索已取消" {
			t.Fatalf("父 ctx 取消时应返回已取消错误，got=%v", err)
		}
	})
}

// TestExploreCodebaseInvalidArgs 验证参数解析与必填字段校验。
func TestExploreCodebaseInvalidArgs(t *testing.T) {
	tool := NewExploreCodebaseTool(&recordingProvider{})

	if _, err := tool.Execute(context.Background(), `{bad json`); err == nil || !strings.HasPrefix(err.Error(), "错误: 参数解析失败") {
		t.Fatalf("非法 JSON 应返回参数解析错误，got=%v", err)
	}
	if _, err := tool.Execute(context.Background(), `{"question":"   "}`); err == nil || err.Error() != "错误: question 不能为空" {
		t.Fatalf("空 question 应返回错误，got=%v", err)
	}
}
