package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Tool 定义暴露给模型的工具 Schema
type Tool struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}

// getTools 返回可用工具列表
func getTools() []Tool {
	return []Tool{
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "read_file",
				Description: "读取本地文件的完整内容。当用户询问某个文件内容或需要查看代码时使用。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{
							"type":        "string",
							"description": "要读取的文件路径，例如 go.mod 或 main.go",
						},
					},
					"required": []string{"path"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "list_dir",
				Description: "列出指定目录下的文件和子目录。当需要了解项目结构或查找文件时使用。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{
							"type":        "string",
							"description": "目录路径，默认为当前目录 '.'",
						},
					},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "write_file",
				Description: "创建新文件或覆盖写入已有文件的完整内容。适合新建文件。",
				Parameters: map[string]any{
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
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "edit_file",
				Description: "精确替换文件中的某一段文本。修改已有代码时优先使用此工具，old_text 必须在文件中唯一匹配。",
				Parameters: map[string]any{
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
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "run_command",
				Description: "在本地终端执行一条 shell 命令（如 go test、go build、git status 等），返回标准输出和错误输出。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"command": map[string]any{
							"type":        "string",
							"description": "要执行的命令，例如 go test ./... 或 go version",
						},
					},
					"required": []string{"command"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "glob",
				Description: "按文件名通配符在工作区内递归查找文件（例如 *.go、*.md）。当不确定文件在哪个子目录时使用。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"pattern": map[string]any{
							"type":        "string",
							"description": "文件名通配符，例如 *.go 或 *test*",
						},
						"path": map[string]any{
							"type":        "string",
							"description": "起始搜索目录，默认为当前目录 '.'",
						},
					},
					"required": []string{"pattern"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "grep",
				Description: "在工作区的文件内容中搜索指定文本，返回匹配的文件路径、行号和该行内容。定位函数、变量或报错信息时优先使用。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{
							"type":        "string",
							"description": "要搜索的关键字或代码片段",
						},
						"path": map[string]any{
							"type":        "string",
							"description": "起始搜索目录，默认为当前目录 '.'",
						},
					},
					"required": []string{"query"},
				},
			},
		},
	}
}

// needsConfirm 判断工具是否属于修改/执行类操作（需要人工确认后才执行）
func needsConfirm(name string) bool {
	switch name {
	case "write_file", "edit_file", "run_command":
		return true
	default:
		return false
	}
}

// runTool 根据工具名分发并执行对应工具，并统一对超长输出做截断保护
func runTool(name, argsJSON string) string {
	var result string
	switch name {
	case "read_file":
		result = readFile(argsJSON)
	case "list_dir":
		result = listDir(argsJSON)
	case "write_file":
		result = writeFile(argsJSON)
	case "edit_file":
		result = editFile(argsJSON)
	case "run_command":
		result = runCommand(argsJSON)
	case "glob":
		result = globTool(argsJSON)
	case "grep":
		result = grepTool(argsJSON)
	default:
		result = "未知工具: " + name
	}
	return truncateOutput(result, 12000)
}

// safePath 校验目标路径是否位于当前工作区内部，防止 ../ 越界读写
func safePath(p string) (string, error) {
	if p == "" {
		p = "."
	}
	root, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("获取工作目录失败: %w", err)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("获取绝对路径失败: %w", err)
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return "", fmt.Errorf("拒绝访问工作区外的路径: %s", p)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("拒绝访问工作区外的路径: %s", p)
	}
	return abs, nil
}

// truncateOutput 当工具返回文本超过 maxChars 个字符时进行截断，防止撑爆上下文
func truncateOutput(s string, maxChars int) string {
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	return string(runes[:maxChars]) + fmt.Sprintf("\n... (输出过长已截断，仅显示前 %d / %d 字符)", maxChars, len(runes))
}

// isIgnoredDir 判断遍历时是否需要跳过常见的无关目录
func isIgnoredDir(name string) bool {
	return name == ".git" || name == ".idea" || name == "node_modules"
}

type readFileArgs struct {
	Path string `json:"path"`
}

// readFile 读取指定路径的文件内容
func readFile(argsJSON string) string {
	var args readFileArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}

	path, err := safePath(args.Path)
	if err != nil {
		return err.Error()
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("读取文件失败: %v", err)
	}
	return string(data)
}

type listDirArgs struct {
	Path string `json:"path"`
}

// listDir 列出指定目录下的文件和子目录
func listDir(argsJSON string) string {
	var args listDirArgs
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf("解析路径参数失败: %v", err)
		}
	}
	if args.Path == "" {
		args.Path = "."
	}
	path, err := safePath(args.Path)
	if err != nil {
		return err.Error()
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return fmt.Sprintf("读取目录失败: %v", err)
	}

	var sb strings.Builder
	for _, entry := range entries {
		name := entry.Name()
		if name == ".git" || name == ".idea" {
			continue
		}
		sb.WriteString(name)
		if entry.IsDir() {
			sb.WriteString("/")
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

type writeFileArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// writeFile 新建或覆盖写入文件
func writeFile(argsJSON string) string {
	var args writeFileArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	path, err := safePath(args.Path)
	if err != nil {
		return err.Error()
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Sprintf("创建父目录失败: %v", err)
	}
	if err := os.WriteFile(path, []byte(args.Content), 0644); err != nil {
		return fmt.Sprintf("写入文件失败: %v", err)
	}
	return fmt.Sprintf("已成功写入文件: %s", args.Path)
}

type editFileArgs struct {
	Path    string `json:"path"`
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
}

// editFile 精确替换文件中的唯一片段
func editFile(argsJSON string) string {
	var args editFileArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	if args.OldText == "" {
		return "old_text 不能为空"
	}
	path, err := safePath(args.Path)
	if err != nil {
		return err.Error()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("读取文件失败: %v", err)
	}
	content := string(data)
	count := strings.Count(content, args.OldText)
	if count == 0 {
		return "未找到匹配的 old_text，请先 read_file 确认文件最新内容"
	}
	if count > 1 {
		return fmt.Sprintf("old_text 匹配到了 %d 处，请提供更多上下文使其唯一", count)
	}
	newContent := strings.Replace(content, args.OldText, args.NewText, 1)
	if err := os.WriteFile(path, []byte(newContent), 0644); err != nil {
		return fmt.Sprintf("写入文件失败: %v", err)
	}
	return fmt.Sprintf("已成功修改文件: %s", args.Path)
}

type runCommandArgs struct {
	Command string `json:"command"`
}

// runCommand 执行本地终端命令（带 30 秒超时保护）
func runCommand(argsJSON string) string {
	var args runCommandArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-Command", args.Command)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Sprintf("命令执行失败: %v\n输出:\n%s", err, string(output))
	}
	if strings.TrimSpace(string(output)) == "" {
		return "命令执行成功（无输出）"
	}
	return string(output)
}

type globArgs struct {
	Pattern string `json:"pattern"`
	Path    string `json:"path"`
}

// globTool 按文件名通配符递归查找工作区文件
func globTool(argsJSON string) string {
	var args globArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	if args.Pattern == "" {
		return "pattern 不能为空"
	}
	root, err := safePath(args.Path)
	if err != nil {
		return err.Error()
	}

	var matches []string
	const maxMatches = 100

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			return nil
		}
		if d.IsDir() {
			if isIgnoredDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		matched, err := filepath.Match(args.Pattern, d.Name())
		if err != nil || !matched {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		matches = append(matches, filepath.ToSlash(rel))
		if len(matches) >= maxMatches {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return fmt.Sprintf("搜索目录失败: %v", err)
	}

	if len(matches) == 0 {
		return "未找到匹配的文件"
	}
	return strings.Join(matches, "\n")
}

type grepArgs struct {
	Query string `json:"query"`
	Path  string `json:"path"`
}

// grepTool 在工作区文件内容中搜索关键字，返回 "文件:行号: 内容"
func grepTool(argsJSON string) string {
	var args grepArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	if args.Query == "" {
		return "query 不能为空"
	}
	root, err := safePath(args.Path)
	if err != nil {
		return err.Error()
	}

	var matches []string
	const maxMatches = 50

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			return nil
		}
		if d.IsDir() {
			if isIgnoredDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 1<<20 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		content := string(data)
		if strings.Contains(content, "\x00") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)

		lines := strings.Split(content, "\n")
		for i, line := range lines {
			if strings.Contains(line, args.Query) {
				matches = append(matches, fmt.Sprintf("%s:%d: %s", rel, i+1, strings.TrimSpace(line)))
				if len(matches) >= maxMatches {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Sprintf("搜索目录失败: %v", err)
	}

	if len(matches) == 0 {
		return "未找到匹配的内容"
	}
	return strings.Join(matches, "\n")
}
