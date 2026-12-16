package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// GlobTool 按文件名通配符递归查找工作区文件
type GlobTool struct{}

func (GlobTool) Name() string        { return "glob" }
func (GlobTool) NeedsConfirm() bool  { return false }
func (GlobTool) Description() string { return "按文件名通配符在工作区内递归查找文件（例如 *.go、*.md）。当不确定文件在哪个子目录时使用。" }
func (GlobTool) Parameters() any {
	return map[string]any{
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
	}
}

func (GlobTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var args struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}
	if args.Pattern == "" {
		return "", errors.New("pattern 不能为空")
	}
	root, err := safePath(args.Path)
	if err != nil {
		return "", err
	}

	var matches []string
	const maxMatches = 100

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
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
		return "", fmt.Errorf("搜索目录失败: %w", err)
	}

	if len(matches) == 0 {
		return "未找到匹配的文件", nil
	}
	return strings.Join(matches, "\n"), nil
}

// GrepTool 在工作区文件内容中搜索关键字
type GrepTool struct{}

func (GrepTool) Name() string        { return "grep" }
func (GrepTool) NeedsConfirm() bool  { return false }
func (GrepTool) Description() string { return "在工作区的文件内容中搜索指定文本，返回匹配的文件路径、行号和该行内容。定位函数、变量或报错信息时优先使用。" }
func (GrepTool) Parameters() any {
	return map[string]any{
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
	}
}

func (GrepTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var args struct {
		Query string `json:"query"`
		Path  string `json:"path"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}
	if args.Query == "" {
		return "", errors.New("query 不能为空")
	}
	root, err := safePath(args.Path)
	if err != nil {
		return "", err
	}

	var matches []string
	const maxMatches = 50

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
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
		return "", fmt.Errorf("搜索目录失败: %w", err)
	}

	if len(matches) == 0 {
		return "未找到匹配的内容", nil
	}
	return strings.Join(matches, "\n"), nil
}
