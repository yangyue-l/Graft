package tools

import (
	"fmt"
	"strings"
	"testing"
)

func TestFormatDiffNewFile(t *testing.T) {
	got := formatDiff("hello.txt", "", "line1\nline2")
	if !strings.Contains(got, "--- a/hello.txt") || !strings.Contains(got, "+++ b/hello.txt") {
		t.Fatalf("缺少文件头: %s", got)
	}
	if !strings.Contains(got, "+ line1") || !strings.Contains(got, "+ line2") {
		t.Fatalf("应包含新增行: %s", got)
	}
	if strings.Contains(got, "\n- ") {
		t.Fatalf("新建文件不应出现删除行: %s", got)
	}
}

func TestFormatDiffModifyWithContext(t *testing.T) {
	oldText := "l1\nl2\nl3\nold\nl5\nl6"
	newText := "l1\nl2\nl3\nnew\nl5\nl6"
	got := formatDiff("demo.go", oldText, newText)

	for _, want := range []string{"  l2", "  l3", "- old", "+ new", "  l5", "  l6"} {
		if !strings.Contains(got, want) {
			t.Fatalf("Diff 缺少期望行 %q，实际输出:\n%s", want, got)
		}
	}
	// l1 超出 diffContextLines(2) 范围，不应出现
	if strings.Contains(got, "  l1") {
		t.Fatalf("不应包含超出上下文范围的 l1:\n%s", got)
	}
}

func TestFormatDiffNoChange(t *testing.T) {
	if got := formatDiff("a.txt", "same\nline", "same\nline"); got != "(文件内容无变化)" {
		t.Fatalf("无变化时返回值不符: got=%q", got)
	}
}

func TestFormatDiffOverlapSafe(t *testing.T) {
	got := formatDiff("dup.txt", "a\na", "a")
	if !strings.Contains(got, "- a") {
		t.Fatalf("重复行删减应正确显示 - a，got:\n%s", got)
	}
}

func TestFormatDiffTruncateLong(t *testing.T) {
	var lines []string
	for i := 0; i < maxDiffLines+15; i++ {
		lines = append(lines, fmt.Sprintf("line-%d", i))
	}
	got := formatDiff("big.txt", "", strings.Join(lines, "\n"))
	if !strings.Contains(got, "... (预览已截断)") {
		t.Fatalf("超长 Diff 应触发截断提示，got:\n%s", got)
	}
}
