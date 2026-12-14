package agent

import (
	"context"
	"fmt"
	"sync"

	"Graft/internal/llm"
	"Graft/internal/tools"
	"Graft/internal/ui"
)

const (
	defaultSystemPrompt     = "你是 Graft，一个简洁高效的本地编程助手。需要了解目录、查看或修改文件、运行命令时请主动调用工具。"
	defaultCompactThreshold = 60000 // 当单次请求 prompt_tokens 达到该阈值时自动触发 Compaction
)

// Agent 负责编排“模型推理 -> 工具调用 -> 人工确认 -> 喂回结果”的主循环
// 注意它只依赖接口（llm.Provider、ui.UI）和工具注册表，不直接碰 HTTP 或标准输入输出
type Agent struct {
	llm              llm.Provider
	tools            *tools.Registry
	ui               ui.UI
	messages         []llm.Message
	maxSteps         int
	totalUsage       llm.Usage
	lastPromptTokens int
	compactThreshold int
	autoApprove      map[string]bool // 当前会话内用户选择 "a" 自动放行的工具名
}

// New 创建一个新的 Agent 实例
func New(provider llm.Provider, registry *tools.Registry, u ui.UI) *Agent {
	return &Agent{
		llm:   provider,
		tools: registry,
		ui:    u,
		messages: []llm.Message{
			{Role: "system", Content: buildSystemPrompt("GRAFT.md")},
		},
		maxSteps:         10,
		compactThreshold: defaultCompactThreshold,
		autoApprove:      make(map[string]bool),
	}
}

// TotalUsage 返回当前会话累计的 Token 消耗
func (a *Agent) TotalUsage() llm.Usage {
	return a.totalUsage
}

// Undo 回滚最近一轮 Agent 对本地文件的全部修改，返回回滚摘要列表。
func (a *Agent) Undo() ([]string, error) {
	if s := a.tools.Snapshots(); s != nil {
		return s.Undo()
	}
	return nil, fmt.Errorf("未启用文件快照功能")
}

// RunTurn 处理用户输入并跑完一整轮 Agent Loop，出错或取消时自动回滚本轮消息历史
func (a *Agent) RunTurn(ctx context.Context, userInput string) error {
	if s := a.tools.Snapshots(); s != nil {
		s.BeginTurn()
		defer s.CommitTurn()
	}
	if a.compactThreshold > 0 && a.lastPromptTokens >= a.compactThreshold {
		a.ui.PrintInfo("[Compact] 上下文 Token 达到阈值，正在自动压缩历史...")
		if err := a.Compact(ctx); err != nil {
			a.ui.PrintError(err)
		}
	}

	prevLen := len(a.messages)
	a.messages = append(a.messages, llm.Message{Role: "user", Content: userInput})
	schemas := a.tools.Schemas()

	var turnUsage llm.Usage

	for step := 0; step < a.maxSteps; step++ {
		if ctx.Err() != nil {
			a.messages = a.messages[:prevLen]
			return ctx.Err()
		}

		a.ui.PrintAssistantPrefix()
		assistantMsg, usage, err := a.llm.ChatStream(ctx, a.messages, schemas, a.ui.PrintText)
		if err != nil {
			a.messages = a.messages[:prevLen]
			return err
		}

		addUsage(&turnUsage, usage)
		addUsage(&a.totalUsage, usage)
		if usage.PromptTokens > 0 {
			a.lastPromptTokens = usage.PromptTokens
		}

		if assistantMsg.Content != "" {
			a.ui.PrintNewline()
		}
		a.messages = append(a.messages, assistantMsg)

		if len(assistantMsg.ToolCalls) == 0 {
			a.ui.PrintUsage(turnUsage, a.totalUsage)
			return nil
		}

		toolMsgs := a.executeToolCalls(ctx, assistantMsg.ToolCalls)
		a.messages = append(a.messages, toolMsgs...)

		if ctx.Err() != nil {
			a.messages = a.messages[:prevLen]
			return ctx.Err()
		}
	}

	a.ui.PrintInfo("\n[提示] 达到最大步数限制，已停止")
	return nil
}

// allReadOnly 判断本批工具调用是否全部为无需人工确认的只读工具。
func (a *Agent) allReadOnly(calls []llm.ToolCall) bool {
	for _, tc := range calls {
		if a.tools.NeedsConfirm(tc.Function.Name) {
			return false
		}
	}
	return true
}

// executeToolCalls 执行模型单步返回的一批工具调用，并按原始顺序返回对应的 tool 消息列表。
// 当存在多个纯只读工具调用时使用 goroutine + sync.WaitGroup 并发执行，否则按顺序串行执行。
func (a *Agent) executeToolCalls(ctx context.Context, calls []llm.ToolCall) []llm.Message {
	msgs := make([]llm.Message, len(calls))

	if len(calls) > 1 && a.allReadOnly(calls) {
		// 先在主协程按顺序打印所有工具调用信息，避免多个 goroutine 同时打印导致终端输出错乱
		for _, tc := range calls {
			a.ui.PrintToolCall(tc.Function.Name, tc.Function.Arguments)
		}

		var wg sync.WaitGroup
		for i, tc := range calls {
			wg.Add(1)
			go func() {
				defer wg.Done()
				result := a.tools.Execute(ctx, tc.Function.Name, tc.Function.Arguments)
				msgs[i] = llm.Message{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    result,
				}
			}()
		}
		wg.Wait()
		return msgs
	}

	// 串行路径：单工具调用，或包含需要人工确认的高危工具
	for i, tc := range calls {
		a.ui.PrintToolCall(tc.Function.Name, tc.Function.Arguments)

		var result string
		if a.tools.NeedsConfirm(tc.Function.Name) && !a.confirmTool(tc) {
			result = "用户拒绝了本次操作"
		} else {
			result = a.tools.Execute(ctx, tc.Function.Name, tc.Function.Arguments)
		}

		msgs[i] = llm.Message{
			Role:       "tool",
			ToolCallID: tc.ID,
			Content:    result,
		}
	}
	return msgs
}

// confirmTool 负责对需要确认的高危工具执行“预览 Diff -> 检查会话自动授权 -> 交互式 [y/N/a] 确认”。
func (a *Agent) confirmTool(tc llm.ToolCall) bool {
	if diff := a.tools.Preview(tc.Function.Name, tc.Function.Arguments); diff != "" {
		a.ui.PrintInfo(diff)
	}

	if a.autoApprove[tc.Function.Name] {
		a.ui.PrintInfo(fmt.Sprintf("[自动授权] 已自动允许执行 %s", tc.Function.Name))
		return true
	}

	switch a.ui.Confirm("允许执行吗？[y/N/a] (a=本次会话自动允许此类工具): ") {
	case ui.ConfirmAllow:
		return true
	case ui.ConfirmAlways:
		a.autoApprove[tc.Function.Name] = true
		a.ui.PrintInfo(fmt.Sprintf("[自动授权] 本次会话将自动允许 %s", tc.Function.Name))
		return true
	default:
		return false
	}
}
