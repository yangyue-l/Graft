package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yangyue-l/Graft/internal/llm"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	return st
}

// TestStoreSessionLifecycle 验证会话创建、查询、幂等标题更新、Token 累加与列表查询。
func TestStoreSessionLifecycle(t *testing.T) {
	st := openTestStore(t)

	if err := st.CreateSession("s1", "", "deepseek-chat"); err != nil {
		t.Fatalf("CreateSession s1 失败: %v", err)
	}
	if err := st.CreateSession("s2", "初始标题", "deepseek-chat"); err != nil {
		t.Fatalf("CreateSession s2 失败: %v", err)
	}

	// 查询不存在的会话应返回包含 sql.ErrNoRows 的错误
	if _, err := st.GetSession("not-exist"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("不存在的会话应返回 sql.ErrNoRows，got=%v", err)
	}

	// UpdateSessionTitle 仅在 title 为空时生效（幂等）
	if err := st.UpdateSessionTitle("s1", "第一次提问"); err != nil {
		t.Fatalf("UpdateSessionTitle 失败: %v", err)
	}
	if err := st.UpdateSessionTitle("s1", "第二次提问不应覆盖"); err != nil {
		t.Fatalf("UpdateSessionTitle 二次调用失败: %v", err)
	}

	// 多次累加 Token 消耗
	if err := st.UpdateSessionUsage("s1", llm.Usage{
		PromptTokens: 100, CompletionTokens: 40, TotalTokens: 140, PromptCacheHitTokens: 60,
	}); err != nil {
		t.Fatalf("UpdateSessionUsage 第 1 次失败: %v", err)
	}
	if err := st.UpdateSessionUsage("s1", llm.Usage{
		PromptTokens: 200, CompletionTokens: 50, TotalTokens: 250,
		PromptTokensDetails: &llm.PromptTokensDetails{CachedTokens: 120},
	}); err != nil {
		t.Fatalf("UpdateSessionUsage 第 2 次失败: %v", err)
	}

	got, err := st.GetSession("s1")
	if err != nil {
		t.Fatalf("GetSession s1 失败: %v", err)
	}
	if got.Title != "第一次提问" {
		t.Fatalf("Title 应为 %q，got=%q", "第一次提问", got.Title)
	}
	if got.PromptTokens != 300 || got.CachedTokens != 180 || got.CompletionTokens != 90 || got.TotalTokens != 390 {
		t.Fatalf("Token 账单累加不正确: %+v", got)
	}

	list, err := st.ListSessions(10)
	if err != nil {
		t.Fatalf("ListSessions 失败: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("会话总数应为 2，got=%d", len(list))
	}
}

// TestStoreMessagesAndSoftCompaction 验证消息持久化（含 ToolCalls JSON 往返）以及软压缩保留审计历史。
func TestStoreMessagesAndSoftCompaction(t *testing.T) {
	st := openTestStore(t)
	if err := st.CreateSession("s-msg", "", "gpt-4o"); err != nil {
		t.Fatalf("CreateSession 失败: %v", err)
	}

	orig := []llm.Message{
		{Role: "system", Content: "你是 Graft"},
		{Role: "user", Content: "读一下 go.mod"},
		{
			Role: "assistant",
			ToolCalls: []llm.ToolCall{
				{ID: "call-1", Type: "function", Function: llm.ToolCallFunction{Name: "read_file", Arguments: `{"path":"go.mod"}`}},
			},
		},
		{Role: "tool", ToolCallID: "call-1", Content: "module Graft"},
		{Role: "assistant", Content: "模块名是 Graft"},
	}
	for _, m := range orig {
		if err := st.AppendMessage("s-msg", m); err != nil {
			t.Fatalf("AppendMessage 失败: %v", err)
		}
	}

	loaded, err := st.LoadActiveMessages("s-msg")
	if err != nil {
		t.Fatalf("LoadActiveMessages 失败: %v", err)
	}
	if len(loaded) != len(orig) {
		t.Fatalf("活跃消息数应为 %d，got=%d", len(orig), len(loaded))
	}
	if len(loaded[2].ToolCalls) != 1 || loaded[2].ToolCalls[0].Function.Name != "read_file" {
		t.Fatalf("ToolCalls 反序列化不正确: %+v", loaded[2].ToolCalls)
	}
	if loaded[3].ToolCallID != "call-1" {
		t.Fatalf("ToolCallID 应为 call-1，got=%q", loaded[3].ToolCallID)
	}

	// 执行软压缩：旧的 5 条消息置为 is_active = 0，写入 2 条新活跃消息
	compacted := []llm.Message{
		{Role: "system", Content: "你是 Graft"},
		{Role: "user", Content: "[历史对话摘要]\n已读取 go.mod，模块名 Graft"},
	}
	if err := st.ReplaceActiveMessages("s-msg", compacted); err != nil {
		t.Fatalf("ReplaceActiveMessages 失败: %v", err)
	}

	after, err := st.LoadActiveMessages("s-msg")
	if err != nil {
		t.Fatalf("压缩后 LoadActiveMessages 失败: %v", err)
	}
	if len(after) != 2 || after[1].Content != compacted[1].Content {
		t.Fatalf("压缩后活跃消息不符合预期: %+v", after)
	}

	// 验证旧消息仍保留在数据库中用于审计（is_active = 0）
	var archived int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE session_id = ? AND is_active = 0`, "s-msg").Scan(&archived); err != nil {
		t.Fatalf("查询归档消息数失败: %v", err)
	}
	if archived != len(orig) {
		t.Fatalf("归档消息数应为 %d，got=%d", len(orig), archived)
	}
}

// TestStoreToolTracesAndStats 验证工具调用 Trace 落盘及单会话/全局聚合统计。
func TestStoreToolTracesAndStats(t *testing.T) {
	st := openTestStore(t)
	_ = st.CreateSession("s1", "", "m")
	_ = st.CreateSession("s2", "", "m")

	traces := []ToolTrace{
		{SessionID: "s1", ToolName: "read_file", ArgsJSON: `{"path":"a.go"}`, ResultPreview: "ok", DurationMs: 10, IsError: false},
		{SessionID: "s1", ToolName: "read_file", ArgsJSON: `{"path":"b.go"}`, ResultPreview: "ok", DurationMs: 30, IsError: false},
		{SessionID: "s1", ToolName: "run_command", ArgsJSON: `{"cmd":"go test"}`, ResultPreview: "错误: exit 1", DurationMs: 500, IsError: true},
		{SessionID: "s2", ToolName: "read_file", ArgsJSON: `{"path":"c.go"}`, ResultPreview: "ok", DurationMs: 50, IsError: false},
	}
	for _, tr := range traces {
		if err := st.RecordToolTrace(tr); err != nil {
			t.Fatalf("RecordToolTrace 失败: %v", err)
		}
	}

	// 单会话 s1：read_file 2 次(平均 20ms)，run_command 1 次(平均 500ms)
	s1Stats, err := st.GetToolStats("s1")
	if err != nil {
		t.Fatalf("GetToolStats(s1) 失败: %v", err)
	}
	if len(s1Stats) != 2 {
		t.Fatalf("s1 应有 2 类工具统计，got=%d", len(s1Stats))
	}
	if s1Stats[0].ToolName != "read_file" || s1Stats[0].CallCount != 2 || s1Stats[0].AvgDurationMs != 20 {
		t.Fatalf("s1 read_file 统计不正确: %+v", s1Stats[0])
	}

	// 全局统计：read_file 3 次(平均 30ms)，run_command 1 次(平均 500ms)
	allStats, err := st.GetToolStats("")
	if err != nil {
		t.Fatalf("GetToolStats(all) 失败: %v", err)
	}
	if len(allStats) != 2 {
		t.Fatalf("全局应有 2 类工具统计，got=%d", len(allStats))
	}
	if allStats[0].ToolName != "read_file" || allStats[0].CallCount != 3 || allStats[0].AvgDurationMs != 30 {
		t.Fatalf("全局 read_file 统计不正确: %+v", allStats[0])
	}
}
