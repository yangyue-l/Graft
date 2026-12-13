package tools

import (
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
