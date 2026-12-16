package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// safePath 校验目标路径（含符号链接展开后）是否位于当前工作区内部，防止 ../ 或 symlink 越界读写。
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
	if !isWithinDir(root, abs) {
		return "", fmt.Errorf("拒绝访问工作区外的路径: %s", p)
	}

	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	realAbs, err := resolveWithSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("解析路径符号链接失败: %w", err)
	}
	if !isWithinDir(realRoot, realAbs) {
		return "", fmt.Errorf("拒绝访问工作区外的路径: %s", p)
	}
	return abs, nil
}

// isWithinDir 判断 target 是否位于 base 目录之内（含 base 本身）。
func isWithinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveWithSymlinks 展开路径中已存在前缀的符号链接，尚未创建的末尾路径段原样保留。
func resolveWithSymlinks(absPath string) (string, error) {
	resolved, err := filepath.EvalSymlinks(absPath)
	if err == nil {
		return resolved, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	var tail []string
	cur := absPath
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return absPath, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		base, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				base = filepath.Join(base, tail[i])
			}
			return base, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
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
	return name == ".git" || name == ".idea" || name == "node_modules" || name == ".graft"
}
