package skills

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadDir_MissingDir(t *testing.T) {
	cat, err := LoadDir(filepath.Join(t.TempDir(), "not-exist"))
	if err != nil {
		t.Fatalf("expected nil error for missing dir, got: %v", err)
	}
	if cat.Count() != 0 {
		t.Fatalf("expected 0 skills, got %d", cat.Count())
	}
	if cat.PromptSection() != "" {
		t.Fatalf("expected empty prompt section, got %q", cat.PromptSection())
	}
}

func TestLoadDir_ParseSortAndPromptSection(t *testing.T) {
	root := t.TempDir()

	writeSkill := func(dirName, content string) {
		t.Helper()
		dir := filepath.Join(root, dirName)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 带 UTF-8 BOM、CRLF 和引号的 frontmatter
	writeSkill("zeta", "\uFEFF---\r\nname: \"z-skill\"\r\ndescription: 'Zeta 技能简介'\r\n---\r\n# Zeta 正文\r\n秘密正文内容Z")
	// 普通 frontmatter
	writeSkill("alpha", "---\nname: a-skill\ndescription: Alpha 技能简介\n---\n# Alpha 正文\n秘密正文内容A")
	// 无 frontmatter：名称回退为目录名，简介回退为 "无简介"
	writeSkill("plain", "# Plain 正文\n直接正文内容")

	// 无 SKILL.md 的空目录和散落文件应被忽略
	if err := os.MkdirAll(filepath.Join(root, "empty-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "stray.md"), []byte("ignore me"), 0o600); err != nil {
		t.Fatal(err)
	}

	cat, err := LoadDir(root)
	if err != nil {
		t.Fatalf("LoadDir failed: %v", err)
	}
	if cat.Count() != 3 {
		t.Fatalf("expected 3 skills, got %d", cat.Count())
	}

	wantNames := []string{"a-skill", "plain", "z-skill"}
	if got := cat.Names(); !reflect.DeepEqual(got, wantNames) {
		t.Fatalf("Names() = %v, want %v", got, wantNames)
	}

	// 验证 PromptSection 顺序稳定且只含摘要、不含正文（渐进式加载）
	section := cat.PromptSection()
	idxA := strings.Index(section, "`a-skill`: Alpha 技能简介")
	idxP := strings.Index(section, "`plain`: 无简介")
	idxZ := strings.Index(section, "`z-skill`: Zeta 技能简介")
	if idxA < 0 || idxP < 0 || idxZ < 0 {
		t.Fatalf("PromptSection missing entries:\n%s", section)
	}
	if !(idxA < idxP && idxP < idxZ) {
		t.Fatalf("PromptSection not sorted deterministically:\n%s", section)
	}
	if strings.Contains(section, "秘密正文内容A") || strings.Contains(section, "秘密正文内容Z") {
		t.Fatalf("PromptSection should not include full skill body:\n%s", section)
	}
}

func TestLoadSkillTool_Execute(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "testing")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: go-test\ndescription: Go 测试规范\n---\n1. 使用 table-driven tests\n2. 跑 go test -race"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(md), 0o600); err != nil {
		t.Fatal(err)
	}

	cat, err := LoadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	tool := LoadSkillTool{Catalog: cat}

	if tool.NeedsConfirm() {
		t.Fatal("load_skill should be read-only (NeedsConfirm == false)")
	}

	// 正常加载
	res, err := tool.Execute(context.Background(), `{"name":"go-test"}`)
	if err != nil {
		t.Fatalf("unexpected load_skill error: %v", err)
	}
	if !strings.Contains(res, "# Skill: go-test") || !strings.Contains(res, "table-driven tests") {
		t.Fatalf("unexpected load_skill result: %q", res)
	}

	// 技能不存在：应返回错误并列出可用技能
	if _, err := tool.Execute(context.Background(), `{"name":"unknown"}`); err == nil || !strings.Contains(err.Error(), "未找到技能") || !strings.Contains(err.Error(), "go-test") {
		t.Fatalf("expected available skill list in error, got: %v", err)
	}

	// 参数非法或为空
	if _, err := tool.Execute(context.Background(), `{bad`); err == nil || !strings.Contains(err.Error(), "参数解析失败") {
		t.Fatalf("expected parse error, got: %v", err)
	}
	if _, err := tool.Execute(context.Background(), `{"name":"  "}`); err == nil || !strings.Contains(err.Error(), "不能为空") {
		t.Fatalf("expected empty name error, got: %v", err)
	}
}
