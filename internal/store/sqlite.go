package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/yangyue-l/Graft/internal/llm"

	_ "modernc.org/sqlite" // 注册纯 Go SQLite 驱动（驱动名 "sqlite"），零 CGO 依赖
)

// SessionSummary 表示单条会话的摘要与 Token 账单，用于 /sessions 与 /stats 展示。
type SessionSummary struct {
	ID               string
	Title            string
	Model            string
	CreatedAt        time.Time
	UpdatedAt        time.Time
	PromptTokens     int
	CachedTokens     int
	CompletionTokens int
	TotalTokens      int
}

// ToolTrace 表示单次工具调用的可观测性轨迹记录。
type ToolTrace struct {
	SessionID     string
	ToolName      string
	ArgsJSON      string
	ResultPreview string
	DurationMs    int64
	IsError       bool
}

// ToolStat 表示某个工具在历史或当前会话中的聚合统计，用于 /stats 与 Eval 展示。
type ToolStat struct {
	ToolName      string
	CallCount     int
	ErrorCount    int
	AvgDurationMs float64
}

// Store 封装 SQLite 数据库连接，提供会话、消息历史与工具调用 Trace 的持久化能力。
type Store struct {
	db *sql.DB
}

// Open 打开（或自动创建）指定路径的 SQLite 数据库，开启 WAL 模式并初始化表结构。
func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
			return nil, fmt.Errorf("创建数据库目录失败: %w", err)
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 失败: %w", err)
	}
	// SQLite 单写多读特性：限制最大打开连接数为 1，可彻底避免并发写时的 SQLITE_BUSY 锁冲突
	db.SetMaxOpenConns(1)

	s := &Store{db: db}
	if err := s.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭底层数据库连接。
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// initSchema 创建 sessions、messages、tool_traces 三张核心表。
func (s *Store) initSchema() error {
	const ddl = `
PRAGMA journal_mode = WAL;
PRAGMA busy_timeout = 5000;
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS sessions (
	id                TEXT PRIMARY KEY,
	title             TEXT NOT NULL DEFAULT '',
	model             TEXT NOT NULL DEFAULT '',
	created_at        TEXT NOT NULL,
	updated_at        TEXT NOT NULL,
	prompt_tokens     INTEGER NOT NULL DEFAULT 0,
	cached_tokens     INTEGER NOT NULL DEFAULT 0,
	completion_tokens INTEGER NOT NULL DEFAULT 0,
	total_tokens      INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS messages (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id      TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	role            TEXT NOT NULL,
	content         TEXT NOT NULL DEFAULT '',
	tool_calls_json TEXT NOT NULL DEFAULT '',
	tool_call_id    TEXT NOT NULL DEFAULT '',
	is_active       INTEGER NOT NULL DEFAULT 1,
	created_at      TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_messages_session_active
	ON messages(session_id, is_active, id);

CREATE TABLE IF NOT EXISTS tool_traces (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id     TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	tool_name      TEXT NOT NULL,
	args_json      TEXT NOT NULL DEFAULT '',
	result_preview TEXT NOT NULL DEFAULT '',
	duration_ms    INTEGER NOT NULL DEFAULT 0,
	is_error       INTEGER NOT NULL DEFAULT 0,
	created_at     TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tool_traces_session
	ON tool_traces(session_id);
`
	if _, err := s.db.Exec(ddl); err != nil {
		return fmt.Errorf("初始化数据库表结构失败: %w", err)
	}
	return nil
}

// CreateSession 创建一条新的会话记录。
func (s *Store) CreateSession(id, title, model string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(
		`INSERT INTO sessions (id, title, model, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		id, title, model, now, now,
	)
	if err != nil {
		return fmt.Errorf("创建会话记录失败: %w", err)
	}
	return nil
}

// AppendMessage 向指定会话追加一条活跃消息（is_active = 1），并刷新会话的 updated_at。
func (s *Store) AppendMessage(sessionID string, msg llm.Message) error {
	toolCallsJSON := ""
	if len(msg.ToolCalls) > 0 {
		raw, err := json.Marshal(msg.ToolCalls)
		if err != nil {
			return fmt.Errorf("序列化 tool_calls 失败: %w", err)
		}
		toolCallsJSON = string(raw)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(
		`INSERT INTO messages (session_id, role, content, tool_calls_json, tool_call_id, is_active, created_at)
		 VALUES (?, ?, ?, ?, ?, 1, ?)`,
		sessionID, msg.Role, msg.Content, toolCallsJSON, msg.ToolCallID, now,
	)
	if err != nil {
		return fmt.Errorf("写入消息失败: %w", err)
	}

	if _, err := s.db.Exec(`UPDATE sessions SET updated_at = ? WHERE id = ?`, now, sessionID); err != nil {
		return fmt.Errorf("更新会话活跃时间失败: %w", err)
	}
	return nil
}

// LoadActiveMessages 按顺序加载指定会话的所有活跃消息（is_active = 1），用于 --resume 恢复上下文。
func (s *Store) LoadActiveMessages(sessionID string) ([]llm.Message, error) {
	rows, err := s.db.Query(
		`SELECT role, content, tool_calls_json, tool_call_id
		 FROM messages
		 WHERE session_id = ? AND is_active = 1
		 ORDER BY id ASC`,
		sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("查询活跃消息失败: %w", err)
	}
	defer rows.Close()

	var msgs []llm.Message
	for rows.Next() {
		var msg llm.Message
		var tcJSON string
		if err := rows.Scan(&msg.Role, &msg.Content, &tcJSON, &msg.ToolCallID); err != nil {
			return nil, fmt.Errorf("扫描消息记录失败: %w", err)
		}
		if tcJSON != "" {
			if err := json.Unmarshal([]byte(tcJSON), &msg.ToolCalls); err != nil {
				return nil, fmt.Errorf("反序列化 tool_calls 失败: %w", err)
			}
		}
		msgs = append(msgs, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历消息结果集失败: %w", err)
	}
	return msgs, nil
}

// UpdateSessionUsage 将本次请求的 Token 增量累加到会话账单中。
func (s *Store) UpdateSessionUsage(sessionID string, delta llm.Usage) error {
	if delta.TotalTokens == 0 && delta.PromptTokens == 0 && delta.CompletionTokens == 0 {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(
		`UPDATE sessions
		 SET prompt_tokens     = prompt_tokens + ?,
		     cached_tokens     = cached_tokens + ?,
		     completion_tokens = completion_tokens + ?,
		     total_tokens      = total_tokens + ?,
		     updated_at        = ?
		 WHERE id = ?`,
		delta.PromptTokens, delta.CachedTokens(), delta.CompletionTokens, delta.TotalTokens, now, sessionID,
	)
	if err != nil {
		return fmt.Errorf("更新会话 Token 统计失败: %w", err)
	}
	return nil
}

// ListSessions 按最近活跃时间倒序返回历史会话列表，用于 /sessions 展示。
func (s *Store) ListSessions(limit int) ([]SessionSummary, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(
		`SELECT id, title, model, created_at, updated_at,
		        prompt_tokens, cached_tokens, completion_tokens, total_tokens
		 FROM sessions
		 ORDER BY updated_at DESC
		 LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("查询历史会话失败: %w", err)
	}
	defer rows.Close()

	var list []SessionSummary
	for rows.Next() {
		var item SessionSummary
		var createdStr, updatedStr string
		if err := rows.Scan(
			&item.ID, &item.Title, &item.Model, &createdStr, &updatedStr,
			&item.PromptTokens, &item.CachedTokens, &item.CompletionTokens, &item.TotalTokens,
		); err != nil {
			return nil, fmt.Errorf("扫描会话记录失败: %w", err)
		}
		item.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)
		item.UpdatedAt, _ = time.Parse(time.RFC3339, updatedStr)
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历会话结果集失败: %w", err)
	}
	return list, nil
}

// GetSession 根据会话 ID 查询单条会话摘要与累计 Token 账单，用于 --resume 恢复上下文。
func (s *Store) GetSession(id string) (SessionSummary, error) {
	const query = `SELECT id, title, model, created_at, updated_at,
	                      prompt_tokens, cached_tokens, completion_tokens, total_tokens
	               FROM sessions
	               WHERE id = ?`
	var item SessionSummary
	var createdStr, updatedStr string
	err := s.db.QueryRow(query, id).Scan(
		&item.ID, &item.Title, &item.Model, &createdStr, &updatedStr,
		&item.PromptTokens, &item.CachedTokens, &item.CompletionTokens, &item.TotalTokens,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SessionSummary{}, fmt.Errorf("未找到会话 %q: %w", id, err)
		}
		return SessionSummary{}, fmt.Errorf("查询会话失败: %w", err)
	}
	item.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)
	item.UpdatedAt, _ = time.Parse(time.RFC3339, updatedStr)
	return item, nil
}

// UpdateSessionTitle 在会话标题为空时写入首条用户消息摘要作为标题。
func (s *Store) UpdateSessionTitle(sessionID, title string) error {
	if title == "" {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(
		`UPDATE sessions SET title = ?, updated_at = ? WHERE id = ? AND title = ''`,
		title, now, sessionID,
	)
	if err != nil {
		return fmt.Errorf("更新会话标题失败: %w", err)
	}
	return nil
}

// ReplaceActiveMessages 在单个事务中执行软压缩：将当前活跃消息全部标记为 is_active = 0，再写入压缩后的新活跃消息列表。
func (s *Store) ReplaceActiveMessages(sessionID string, activeMsgs []llm.Message) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开启事务失败: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec(
		`UPDATE messages SET is_active = 0 WHERE session_id = ? AND is_active = 1`,
		sessionID,
	); err != nil {
		return fmt.Errorf("归档旧消息失败: %w", err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	for _, msg := range activeMsgs {
		toolCallsJSON := ""
		if len(msg.ToolCalls) > 0 {
			raw, err := json.Marshal(msg.ToolCalls)
			if err != nil {
				return fmt.Errorf("序列化 tool_calls 失败: %w", err)
			}
			toolCallsJSON = string(raw)
		}
		if _, err := tx.Exec(
			`INSERT INTO messages (session_id, role, content, tool_calls_json, tool_call_id, is_active, created_at)
			 VALUES (?, ?, ?, ?, ?, 1, ?)`,
			sessionID, msg.Role, msg.Content, toolCallsJSON, msg.ToolCallID, now,
		); err != nil {
			return fmt.Errorf("写入压缩后消息失败: %w", err)
		}
	}

	if _, err := tx.Exec(`UPDATE sessions SET updated_at = ? WHERE id = ?`, now, sessionID); err != nil {
		return fmt.Errorf("更新会话活跃时间失败: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交软压缩事务失败: %w", err)
	}
	return nil
}

// RecordToolTrace 记录单次工具调用的执行轨迹（耗时、参数、结果摘要、是否出错）。
func (s *Store) RecordToolTrace(trace ToolTrace) error {
	isErr := 0
	if trace.IsError {
		isErr = 1
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(
		`INSERT INTO tool_traces (session_id, tool_name, args_json, result_preview, duration_ms, is_error, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		trace.SessionID, trace.ToolName, trace.ArgsJSON, trace.ResultPreview, trace.DurationMs, isErr, now,
	)
	if err != nil {
		return fmt.Errorf("记录工具调用轨迹失败: %w", err)
	}
	return nil
}

// GetToolStats 聚合统计工具调用次数与平均耗时；若 sessionID 为空则统计全局历史。
func (s *Store) GetToolStats(sessionID string) ([]ToolStat, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if sessionID == "" {
		rows, err = s.db.Query(
			`SELECT tool_name, COUNT(*), COALESCE(SUM(is_error), 0), AVG(duration_ms)
			 FROM tool_traces
			 GROUP BY tool_name
			 ORDER BY COUNT(*) DESC, tool_name ASC`,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT tool_name, COUNT(*), COALESCE(SUM(is_error), 0), AVG(duration_ms)
			 FROM tool_traces
			 WHERE session_id = ?
			 GROUP BY tool_name
			 ORDER BY COUNT(*) DESC, tool_name ASC`,
			sessionID,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("查询工具调用统计失败: %w", err)
	}
	defer rows.Close()

	var stats []ToolStat
	for rows.Next() {
		var st ToolStat
		if err := rows.Scan(&st.ToolName, &st.CallCount, &st.ErrorCount, &st.AvgDurationMs); err != nil {
			return nil, fmt.Errorf("扫描工具统计记录失败: %w", err)
		}
		stats = append(stats, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历工具统计结果集失败: %w", err)
	}
	return stats, nil
}
