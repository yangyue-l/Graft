package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/yangyue-l/Graft/internal/llm"
	"github.com/yangyue-l/Graft/internal/store"
	"github.com/yangyue-l/Graft/internal/tools"
	"github.com/yangyue-l/Graft/internal/ui"
)

const (
	defaultSystemPrompt     = "你是 Graft，一个简洁高效的本地编程助手。需要了解目录、查看或修改文件、运行命令时请主动调用工具。"
	defaultCompactThreshold = 60000 // 当单次请求 prompt_tokens 达到该阈值时自动触发 Compaction
	maxTitleRunes           = 40    // 会话标题最大字符数（取首条用户提问前 40 字）
	maxTracePreviewRunes    = 200   // 工具调用 Trace 结果摘要最大字符数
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
	autoApproveAll   bool            // 非交互模式（--auto-approve）下全局自动放行所有高危工具
	store            *store.Store    // 可选持久化存储；为 nil 时纯内存运行（兼容单测）
	sessionID        string          // 当前绑定的会话 ID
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

// SetMaxSteps 设置单轮对话允许的最大推理与工具调用步数（仅当 n > 0 时生效）。
func (a *Agent) SetMaxSteps(n int) {
	if n > 0 {
		a.maxSteps = n
	}
}

// SetAutoApproveAll 开关全局自动放行模式；开启后高危工具将跳过交互式确认。
func (a *Agent) SetAutoApproveAll(enabled bool) {
	a.autoApproveAll = enabled
}

// SetStore 为新会话绑定持久化存储，并将初始 System Prompt 写入数据库。
func (a *Agent) SetStore(s *store.Store, sessionID string) {
	a.store = s
	a.sessionID = sessionID
	if len(a.messages) > 0 {
		a.persistMessage(a.messages[0])
	}
}

// RestoreSession 从持久化存储中恢复指定 ID 的历史会话（活跃消息与累计 Token 账单）。
func (a *Agent) RestoreSession(s *store.Store, sessionID string) error {
	summary, err := s.GetSession(sessionID)
	if err != nil {
		return fmt.Errorf("查询会话失败: %w", err)
	}
	msgs, err := s.LoadActiveMessages(sessionID)
	if err != nil {
		return fmt.Errorf("加载活跃历史消息失败: %w", err)
	}

	a.store = s
	a.sessionID = sessionID
	if len(msgs) > 0 {
		a.messages = msgs
	}
	a.totalUsage = llm.Usage{
		PromptTokens:         summary.PromptTokens,
		CompletionTokens:     summary.CompletionTokens,
		TotalTokens:          summary.TotalTokens,
		PromptCacheHitTokens: summary.CachedTokens,
	}
	return nil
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
		a.persistUsage(usage)
		if usage.PromptTokens > 0 {
			a.lastPromptTokens = usage.PromptTokens
		}

		if assistantMsg.Content != "" {
			a.ui.PrintNewline()
		}
		a.messages = append(a.messages, assistantMsg)

		if len(assistantMsg.ToolCalls) == 0 {
			a.persistTurnMessages(a.messages[prevLen:], userInput)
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

	a.persistTurnMessages(a.messages[prevLen:], userInput)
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
				result := a.executeAndTrace(ctx, tc)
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
			a.recordToolTrace(tc, result, 0)
		} else {
			result = a.executeAndTrace(ctx, tc)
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

	if a.autoApproveAll || a.autoApprove[tc.Function.Name] {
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

// executeAndTrace 执行单个工具调用，并记录其耗时与结果摘要到持久化存储。
func (a *Agent) executeAndTrace(ctx context.Context, tc llm.ToolCall) string {
	start := time.Now()
	result := a.tools.Execute(ctx, tc.Function.Name, tc.Function.Arguments)
	a.recordToolTrace(tc, result, time.Since(start))
	return result
}

// persistTurnMessages 将本轮新增消息依次落盘，并在首轮自动填充会话标题。
func (a *Agent) persistTurnMessages(msgs []llm.Message, userInput string) {
	for _, m := range msgs {
		a.persistMessage(m)
	}
	a.updateSessionTitle(userInput)
}

// persistMessage 将单条消息写入持久化存储（未绑定 store 时自动跳过）。
func (a *Agent) persistMessage(msg llm.Message) {
	if a.store == nil || a.sessionID == "" {
		return
	}
	if err := a.store.AppendMessage(a.sessionID, msg); err != nil {
		a.ui.PrintError(fmt.Errorf("持久化消息失败: %w", err))
	}
}

// persistUsage 将单次 LLM 请求的 Token 增量累加到持久化存储。
func (a *Agent) persistUsage(delta llm.Usage) {
	if a.store == nil || a.sessionID == "" {
		return
	}
	if err := a.store.UpdateSessionUsage(a.sessionID, delta); err != nil {
		a.ui.PrintError(fmt.Errorf("持久化 Token 统计失败: %w", err))
	}
}

// updateSessionTitle 使用用户首条提问的截断摘要作为会话标题。
func (a *Agent) updateSessionTitle(userInput string) {
	if a.store == nil || a.sessionID == "" {
		return
	}
	title := truncateRunes(strings.TrimSpace(userInput), maxTitleRunes)
	if err := a.store.UpdateSessionTitle(a.sessionID, title); err != nil {
		a.ui.PrintError(fmt.Errorf("更新会话标题失败: %w", err))
	}
}

// recordToolTrace 将单次工具调用的耗时、结果摘要与错误状态写入 tool_traces 表。
func (a *Agent) recordToolTrace(tc llm.ToolCall, result string, duration time.Duration) {
	if a.store == nil || a.sessionID == "" {
		return
	}
	trace := store.ToolTrace{
		SessionID:     a.sessionID,
		ToolName:      tc.Function.Name,
		ArgsJSON:      tc.Function.Arguments,
		ResultPreview: truncateRunes(result, maxTracePreviewRunes),
		DurationMs:    duration.Milliseconds(),
		IsError:       isToolErrorResult(result),
	}
	if err := a.store.RecordToolTrace(trace); err != nil {
		a.ui.PrintError(fmt.Errorf("记录工具调用轨迹失败: %w", err))
	}
}

// isToolErrorResult 根据工具返回文本的首行判断本次调用是否失败。
// 注意保留 glob/grep 正常空结果（如“未找到匹配的文件/内容”）不被误判为错误。
func isToolErrorResult(result string) bool {
	firstLine, _, _ := strings.Cut(strings.TrimSpace(result), "\n")
	if firstLine == "" {
		return false
	}

	errorPrefixes := []string{
		"错误:",
		"工具执行出错",
		"未知工具",
		"用户拒绝了本次操作",
		"参数解析失败:",
		"解析路径参数失败:",
		"拒绝访问工作区外的路径:",
		"读取文件失败:",
		"写入文件失败:",
		"读取目录失败:",
		"创建父目录失败:",
		"备份文件快照失败:",
		"搜索目录失败:",
		"命令执行失败:",
		"未找到匹配的 old_text",
		"未找到技能 ",
	}
	for _, prefix := range errorPrefixes {
		if strings.HasPrefix(firstLine, prefix) {
			return true
		}
	}
	return strings.HasPrefix(firstLine, "MCP 工具 ") && strings.Contains(firstLine, "调用失败:")
}

// truncateRunes 按 Unicode 字符数（而非字节数）安全截断字符串，避免截断中文导致乱码。
func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "..."
}
