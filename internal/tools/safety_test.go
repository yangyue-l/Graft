package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTruncateOutput 验证按 rune 截断逻辑（示范用例：含中文多字节字符不会截断乱码）
func TestTruncateOutput(t *testing.T) {
	short := "你好Graft"
	if got := truncateOutput(short, 10); got != short {
		t.Fatalf("未超限时应原样返回，got=%q, want=%q", got, short)
	}

	got := truncateOutput("一二三四五六", 3)
	if !strings.HasPrefix(got, "一二三\n... (输出过长已截断") {
		t.Fatalf("截断结果不符合预期: %q", got)
	}
}

// TestSafePath 使用表驱动测试验证工作区路径越界防护。
func TestSafePath(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{name: "空路径默认当前目录", path: "", wantErr: false},
		{name: "当前目录", path: ".", wantErr: false},
		{name: "工作区内相对路径", path: "safety.go", wantErr: false},
		{name: "上一级目录越界", path: "..", wantErr: true},
		{name: "多级相对路径越界", path: "../../outside.txt", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := safePath(tc.path)
			if (err != nil) != tc.wantErr {
				t.Fatalf("safePath(%q) err=%v, wantErr=%v", tc.path, err, tc.wantErr)
			}
		})
	}
}

// TestSafePathBlocksSymlinkEscape 验证指向工作区外部的符号链接（包括其下尚未创建的文件）会被拒绝。
func TestSafePathBlocksSymlinkEscape(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("获取当前目录失败: %v", err)
	}
	outside := t.TempDir()
	workspace := t.TempDir()
	if err := os.Chdir(workspace); err != nil {
		t.Fatalf("切换工作区失败: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	linkPath := filepath.Join(workspace, "escape_link")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("当前环境不支持创建符号链接，跳过测试: %v", err)
	}

	if _, err := safePath("escape_link"); err == nil {
		t.Fatal("指向工作区外部的符号链接目录应被拒绝")
	}
	if _, err := safePath(filepath.Join("escape_link", "new_file.txt")); err == nil {
		t.Fatal("通过符号链接在工作区外新建文件应被拒绝")
	}
}
