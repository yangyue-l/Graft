package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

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
	return name == ".git" || name == ".idea" || name == "node_modules" || name == ".graft"
}
