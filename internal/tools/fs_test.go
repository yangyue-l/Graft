package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestIsIgnoredDir 验证 .graft 及常见无关目录会被遍历工具忽略。
func TestIsIgnoredDir(t *testing.T) {
	ignored := []string{".git", ".idea", "node_modules", ".graft"}
	for _, name := range ignored {
		if !isIgnoredDir(name) {
			t.Errorf("目录 %q 应被忽略", name)
		}
	}
	kept := []string{"cmd", "internal", "docs", ".github"}
	for _, name := range kept {
		if isIgnoredDir(name) {
			t.Errorf("目录 %q 不应被忽略", name)
		}
	}
}

// TestFormatLines 验证行号输出、CRLF 归一化、行范围切片与非法区间提示。
func TestFormatLines(t *testing.T) {
	tests := []struct {
		name      string
		content   string
		startLine int
		endLine   int
		want      string
		wantErr   string
	}{
		{
			name:    "空文件",
			content: "",
			want:    "(空文件)",
		},
		{
			name:    "全量读取含CRLF和末尾换行",
			content: "line1\r\nline2\r\nline3\r\n",
			want:    "1: line1\n2: line2\n3: line3\n",
		},
		{
			name:      "读取中间闭区间",
			content:   "a\nb\nc\nd\n",
			startLine: 2,
			endLine:   3,
			want:      "2: b\n3: c\n... (显示第 2-3 行，共 4 行)\n",
		},
		{
			name:      "endLine超出总行数自动截断到末尾",
			content:   "a\nb\nc\n",
			startLine: 2,
			endLine:   99,
			want:      "2: b\n3: c\n... (显示第 2-3 行，共 3 行)\n",
		},
		{
			name:      "startLine大于总行数返回无效提示",
			content:   "a\nb\n",
			startLine: 5,
			endLine:   10,
			wantErr:   "行号范围无效：请求 5-2，文件共 2 行",
		},
		{
			name:      "startLine大于endLine返回无效提示",
			content:   "a\nb\nc\n",
			startLine: 3,
			endLine:   1,
			wantErr:   "行号范围无效：请求 3-1，文件共 3 行",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := formatLines(tc.content, tc.startLine, tc.endLine)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("formatLines() err=%v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("formatLines() unexpected err=%v", err)
			}
			if got != tc.want {
				t.Fatalf("formatLines() =\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}

// TestReadFileToolWithLineRange 验证 ReadFileTool 按行范围读取真实本地文件。
func TestReadFileToolWithLineRange(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("获取当前目录失败: %v", err)
	}
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("切换临时目录失败: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	target := filepath.Join(tmpDir, "demo.txt")
	if err := os.WriteFile(target, []byte("first\nsecond\nthird\nfourth\n"), 0o644); err != nil {
		t.Fatalf("写入测试文件失败: %v", err)
	}

	tool := ReadFileTool{}
	got, err := tool.Execute(context.Background(), `{"path":"demo.txt","start_line":2,"end_line":3}`)
	if err != nil {
		t.Fatalf("ReadFileTool.Execute() unexpected err=%v", err)
	}
	want := "2: second\n3: third\n... (显示第 2-3 行，共 4 行)\n"
	if got != want {
		t.Fatalf("ReadFileTool.Execute() =\n%q\nwant:\n%q", got, want)
	}
}

// TestNewReadOnlyRegistry 验证只读注册表仅包含 4 个只读工具且拒绝写/执行工具。
func TestNewReadOnlyRegistry(t *testing.T) {
	r := NewReadOnlyRegistry()
	schemas := r.Schemas()

	wantOrder := []string{"read_file", "list_dir", "glob", "grep"}
	if len(schemas) != len(wantOrder) {
		t.Fatalf("只读工具数量应为 %d，got=%d", len(wantOrder), len(schemas))
	}
	for i, wantName := range wantOrder {
		if schemas[i].Function.Name != wantName {
			t.Fatalf("第 %d 个工具应为 %q，got=%q", i, wantName, schemas[i].Function.Name)
		}
		if r.NeedsConfirm(wantName) {
			t.Errorf("只读工具 %q 不应需要人工确认", wantName)
		}
	}

	for _, forbidden := range []string{"write_file", "edit_file", "run_command"} {
		res, err := r.Execute(context.Background(), forbidden, `{}`)
		if err == nil || !strings.HasPrefix(res, "未知工具:") {
			t.Errorf("只读注册表不应允许执行 %q，res=%q, err=%v", forbidden, res, err)
		}
	}
}
