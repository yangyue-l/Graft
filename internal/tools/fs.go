package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ReadFileTool 读取本地文件
type ReadFileTool struct{}

func (ReadFileTool) Name() string {
	return "read_file"
}
func (ReadFileTool) NeedsConfirm() bool {
	return false
}
func (ReadFileTool) Description() string {
	return "读取本地文件内容（带行号输出）。支持通过可选的 start_line 和 end_line 读取指定行范围，适合查看大文件的局部代码。"
}
func (ReadFileTool) Parameters() any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "要读取的文件路径，例如 go.mod 或 cmd/graft/main.go",
			},
			"start_line": map[string]any{
				"type":        "integer",
				"description": "可选，起始行号（从 1 开始，包含该行）。不传或 <= 0 时默认从第 1 行开始。",
			},
			"end_line": map[string]any{
				"type":        "integer",
				"description": "可选，结束行号（从 1 开始，包含该行）。不传或 <= 0 时默认读到文件末尾。",
			},
		},
		"required": []string{"path"},
	}
}

func (ReadFileTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var args struct {
		Path      string `json:"path"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}
	path, err := safePath(args.Path)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取文件失败: %w", err)
	}
	return formatLines(string(data), args.StartLine, args.EndLine)
}

// formatLines 按行切分文件内容，根据可选的 [startLine, endLine] 闭区间输出带行号的文本。
func formatLines(content string, startLine, endLine int) (string, error) {
	if content == "" {
		return "(空文件)", nil
	}

	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.TrimSuffix(normalized, "\n")
	lines := strings.Split(normalized, "\n")
	total := len(lines)

	if startLine <= 0 {
		startLine = 1
	}
	if endLine <= 0 || endLine > total {
		endLine = total
	}
	if startLine > total || startLine > endLine {
		return "", fmt.Errorf("行号范围无效：请求 %d-%d，文件共 %d 行", startLine, endLine, total)
	}

	var sb strings.Builder
	for i := startLine; i <= endLine; i++ {
		fmt.Fprintf(&sb, "%d: %s\n", i, lines[i-1])
	}
	if startLine > 1 || endLine < total {
		fmt.Fprintf(&sb, "... (显示第 %d-%d 行，共 %d 行)\n", startLine, endLine, total)
	}
	return sb.String(), nil
}

// ListDirTool 列出指定目录内容
type ListDirTool struct{}

func (ListDirTool) Name() string {
	return "list_dir"
}
func (ListDirTool) NeedsConfirm() bool {
	return false
}
func (ListDirTool) Description() string {
	return "列出指定目录下的文件和子目录。当需要了解项目结构或查找文件时使用。"
}
func (ListDirTool) Parameters() any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "目录路径，默认为当前目录 '.'",
			},
		},
	}
}

func (ListDirTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var args struct {
		Path string `json:"path"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("解析路径参数失败: %w", err)
		}
	}
	path, err := safePath(args.Path)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", fmt.Errorf("读取目录失败: %w", err)
	}

	var sb strings.Builder
	for _, entry := range entries {
		name := entry.Name()
		if isIgnoredDir(name) {
			continue
		}
		sb.WriteString(name)
		if entry.IsDir() {
			sb.WriteString("/")
		}
		sb.WriteString("\n")
	}
	return sb.String(), nil
}

// WriteFileTool 新建或覆盖写入文件
type WriteFileTool struct {
	// Snapshots 是可选的文件快照存储；非 nil 时在写盘前自动备份原文件，供 /undo 回滚。
	Snapshots *SnapshotStore
}

func (WriteFileTool) Name() string       { return "write_file" }
func (WriteFileTool) NeedsConfirm() bool { return true }
func (WriteFileTool) Description() string {
	return "创建新文件或覆盖写入已有文件的完整内容。适合新建文件。"
}
func (WriteFileTool) Parameters() any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "文件路径，例如 hello.txt 或 notes/demo.go",
			},
			"content": map[string]any{
				"type":        "string",
				"description": "要写入的完整文件内容",
			},
		},
		"required": []string{"path", "content"},
	}
}

func (t WriteFileTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var args struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}
	path, err := safePath(args.Path)
	if err != nil {
		return "", err
	}
	if t.Snapshots != nil {
		if err := t.Snapshots.RecordBeforeWrite(path, args.Path); err != nil {
			return "", fmt.Errorf("备份文件快照失败: %w", err)
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("创建父目录失败: %w", err)
	}
	if err := os.WriteFile(path, []byte(args.Content), 0644); err != nil {
		return "", fmt.Errorf("写入文件失败: %w", err)
	}
	return fmt.Sprintf("已成功写入文件: %s", args.Path), nil
}

// Preview 在人工确认前生成本次 write_file 操作的 Diff 预览。
func (WriteFileTool) Preview(argsJSON string) string {
	var args struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return ""
	}
	path, err := safePath(args.Path)
	if err != nil {
		return ""
	}
	oldContent := ""
	if result, err := os.ReadFile(path); err == nil {
		oldContent = string(result)
	}
	return formatDiff(args.Path, oldContent, args.Content)
}

// EditFileTool 精确替换文件中的唯一片段
type EditFileTool struct {
	// Snapshots 是可选的文件快照存储；非 nil 时在写盘前自动备份原文件，供 /undo 回滚。
	Snapshots *SnapshotStore
}

func (EditFileTool) Name() string       { return "edit_file" }
func (EditFileTool) NeedsConfirm() bool { return true }
func (EditFileTool) Description() string {
	return "精确替换文件中的某一段文本。修改已有代码时优先使用此工具，old_text 必须在文件中唯一匹配。"
}
func (EditFileTool) Parameters() any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "要修改的文件路径",
			},
			"old_text": map[string]any{
				"type":        "string",
				"description": "文件中原有的精确代码片段（需包含足够上下文以保证唯一）",
			},
			"new_text": map[string]any{
				"type":        "string",
				"description": "替换后的新代码片段",
			},
		},
		"required": []string{"path", "old_text", "new_text"},
	}
}

func (t EditFileTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var args struct {
		Path    string `json:"path"`
		OldText string `json:"old_text"`
		NewText string `json:"new_text"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}
	if args.OldText == "" {
		return "", errors.New("old_text 不能为空")
	}
	path, err := safePath(args.Path)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取文件失败: %w", err)
	}
	content := string(data)
	count := strings.Count(content, args.OldText)
	if count == 0 {
		return "", errors.New("未找到匹配的 old_text，请先 read_file 确认文件最新内容")
	}
	if count > 1 {
		return "", fmt.Errorf("old_text 匹配到了 %d 处，请提供更多上下文使其唯一", count)
	}
	if t.Snapshots != nil {
		if err := t.Snapshots.RecordBeforeWrite(path, args.Path); err != nil {
			return "", fmt.Errorf("备份文件快照失败: %w", err)
		}
	}
	newContent := strings.Replace(content, args.OldText, args.NewText, 1)
	if err := os.WriteFile(path, []byte(newContent), 0644); err != nil {
		return "", fmt.Errorf("写入文件失败: %w", err)
	}
	return fmt.Sprintf("已成功修改文件: %s", args.Path), nil
}

// Preview 在人工确认前生成本次 edit_file 操作的 Diff 预览。
func (EditFileTool) Preview(argsJSON string) string {
	var args struct {
		Path    string `json:"path"`
		OldText string `json:"old_text"`
		NewText string `json:"new_text"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return ""
	}

	if args.OldText == "" {
		return ""
	}
	path, err := safePath(args.Path)
	if err != nil {
		return ""
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	content := string(data)
	if strings.Count(content, args.OldText) != 1 {
		return ""
	}
	newContent := strings.Replace(content, args.OldText, args.NewText, 1)
	return formatDiff(args.Path, content, newContent)
}
