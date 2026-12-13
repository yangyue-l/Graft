package tools

import (
	"fmt"
	"strings"
)

const (
	diffContextLines = 2  // Diff 展示变化区间前后保留的上下文行数
	maxDiffLines     = 40 // 单次 Diff 预览最多输出的行数，防止新建大文件时刷屏
)

// Previewer 是工具可选实现的预览接口。
// 在人工确认执行高危操作（如写/改文件）前，系统可通过类型断言检查工具是否支持生成变更预览。
type Previewer interface {
	Preview(argsJSON string) string
}

// splitLines 将文本按换行符拆分为行切片；空字符串返回 nil（表示 0 行，用于区分新建文件）。
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	// 兼容 Windows CRLF，避免 Diff 中出现看不见的 \r 干扰比对
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Split(s, "\n")
}

// formatDiff 生成简洁的 Unified 风格文本差异预览，用于人工确认前展示文件变更。
func formatDiff(path, oldText, newText string) string {
	oldLines := splitLines(oldText)
	newLines := splitLines(newText)
	minLine := min(len(oldLines), len(newLines))

	prefix := 0
	for prefix < minLine && oldLines[prefix] == newLines[prefix] {
		prefix++
	}

	// 注意这里必须是 prefix+suffix < minLine，防止前后缀重叠导致后续切片越界 panic
	suffix := 0
	for prefix+suffix < minLine && oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	if prefix == len(oldLines) && prefix == len(newLines) {
		return "(文件内容无变化)"
	}

	ctxStart := max(0, prefix-diffContextLines)
	oldEnd := len(oldLines) - suffix
	newEnd := len(newLines) - suffix
	ctxEnd := min(len(oldLines), oldEnd+diffContextLines)

	var diffBody []string
	// 1. 前上下文
	for _, line := range oldLines[ctxStart:prefix] {
		diffBody = append(diffBody, "  "+line)
	}
	// 2. 被删除的旧行
	for _, line := range oldLines[prefix:oldEnd] {
		diffBody = append(diffBody, "- "+line)
	}
	// 3. 新增加的新行
	for _, line := range newLines[prefix:newEnd] {
		diffBody = append(diffBody, "+ "+line)
	}
	// 4. 后上下文
	for _, line := range oldLines[oldEnd:ctxEnd] {
		diffBody = append(diffBody, "  "+line)
	}

	if len(diffBody) > maxDiffLines {
		diffBody = append(diffBody[:maxDiffLines], "... (预览已截断)")
	}

	header := fmt.Sprintf("--- a/%s\n+++ b/%s\n", path, path)
	return header + strings.Join(diffBody, "\n")
}
