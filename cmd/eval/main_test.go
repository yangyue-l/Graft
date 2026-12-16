package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yangyue-l/Graft/internal/llm"
	"github.com/yangyue-l/Graft/internal/store"
)

func TestLoadTasksFromRepo(t *testing.T) {
	tasksDir := filepath.Join("..", "..", "eval", "tasks")
	tasks, err := loadTasks(tasksDir, "")
	if err != nil {
		t.Fatalf("loadTasks 失败: %v", err)
	}
	if len(tasks) != 5 {
		t.Fatalf("应加载 5 道 Eval 任务，实际 got=%d", len(tasks))
	}
	for i := 1; i < len(tasks); i++ {
		if tasks[i-1].Name >= tasks[i].Name {
			t.Fatalf("任务应按名称升序排列: %q vs %q", tasks[i-1].Name, tasks[i].Name)
		}
	}

	filtered, err := loadTasks(tasksDir, "semver")
	if err != nil {
		t.Fatalf("loadTasks(filter) 失败: %v", err)
	}
	if len(filtered) != 1 || filtered[0].Name != "03_feature_semver" {
		t.Fatalf("按 semver 过滤应仅返回 03_feature_semver，got=%+v", filtered)
	}
}

func TestProtectedFilesTamperDetection(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "foo_test.go")
	if err := os.WriteFile(target, []byte("package foo\n"), 0o644); err != nil {
		t.Fatalf("写入测试文件失败: %v", err)
	}

	hashes, err := hashProtectedFiles(dir, []string{"foo_test.go"})
	if err != nil {
		t.Fatalf("hashProtectedFiles 失败: %v", err)
	}
	if err := verifyProtectedFiles(dir, hashes); err != nil {
		t.Fatalf("未修改受保护文件时不应报错: %v", err)
	}

	if err := os.WriteFile(target, []byte("package foo // tampered\n"), 0o644); err != nil {
		t.Fatalf("篡改文件失败: %v", err)
	}
	if err := verifyProtectedFiles(dir, hashes); err == nil {
		t.Fatalf("修改受保护文件后应被检测到并报错")
	}
}

func TestParseCoverage(t *testing.T) {
	out := "PASS\ncoverage: 92.5% of statements\nok  \teval_kvstore\t0.123s\n"
	cov, ok := parseCoverage(out)
	if !ok || cov != 92.5 {
		t.Fatalf("parseCoverage() = (%v, %v), want (92.5, true)", cov, ok)
	}
	if _, ok := parseCoverage("?   \teval_kvstore\t[no test files]\n"); ok {
		t.Fatalf("无覆盖率输出时应返回 ok=false")
	}
}

func TestCollectMetricsAndFormatReport(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), ".graft", "graft.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open 失败: %v", err)
	}

	const sid = "sess-eval-1"
	if err := st.CreateSession(sid, "eval task", "test-model"); err != nil {
		t.Fatalf("CreateSession 失败: %v", err)
	}
	_ = st.AppendMessage(sid, llm.Message{Role: "system", Content: "sys"})
	_ = st.AppendMessage(sid, llm.Message{Role: "user", Content: "fix bug"})
	_ = st.AppendMessage(sid, llm.Message{Role: "assistant", Content: "checking"})
	_ = st.AppendMessage(sid, llm.Message{Role: "tool", ToolCallID: "1", Content: "ok"})
	_ = st.AppendMessage(sid, llm.Message{Role: "assistant", Content: "done"})
	_ = st.UpdateSessionUsage(sid, llm.Usage{
		PromptTokens:         1000,
		PromptCacheHitTokens: 600,
		CompletionTokens:     200,
		TotalTokens:          1200,
	})
	_ = st.RecordToolTrace(store.ToolTrace{
		SessionID:  sid,
		ToolName:   "read_file",
		DurationMs: 10,
		IsError:    false,
	})
	_ = st.RecordToolTrace(store.ToolTrace{
		SessionID:  sid,
		ToolName:   "run_command",
		DurationMs: 90,
		IsError:    true,
	})
	_ = st.Close()

	metrics, err := collectMetrics(dbPath)
	if err != nil {
		t.Fatalf("collectMetrics 失败: %v", err)
	}
	if metrics.Model != "test-model" || metrics.Steps != 2 || metrics.PromptTokens != 1000 || metrics.CachedTokens != 600 {
		t.Fatalf("collectMetrics 基础指标不符: %+v", metrics)
	}
	if metrics.ToolCalls != 2 || metrics.ToolErrors != 1 || metrics.AvgToolMs != 50 {
		t.Fatalf("collectMetrics 工具指标不符: %+v", metrics)
	}

	report := formatMarkdownReport("test-model", []TaskResult{
		{
			Task:     TaskSpec{Name: "01_bugfix_lru", Category: "Bug 修复"},
			Passed:   true,
			Duration: 3 * time.Second,
			Metrics:  metrics,
		},
	})
	for _, want := range []string{"01_bugfix_lru", "PASS", "1 / 1", "60.0%", "50.0%"} {
		if !strings.Contains(report, want) {
			t.Fatalf("Markdown 报告缺少预期内容 %q:\n%s", want, report)
		}
	}
}
