package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yangyue-l/Graft/internal/store"
)

// TaskSpec 描述单个 Eval 评测任务的元信息与客观判分规则（对应 task.json）。
type TaskSpec struct {
	Name           string   `json:"name"`
	Category       string   `json:"category"`
	Prompt         string   `json:"prompt"`
	TestArgs       []string `json:"test_args"`
	MinCoverage    float64  `json:"min_coverage,omitempty"`
	ProtectedFiles []string `json:"protected_files,omitempty"`
	Dir            string   `json:"-"`
}

// RunMetrics 记录单道题从 .graft/graft.db 中读取的量化运行指标。
type RunMetrics struct {
	Model            string
	Steps            int
	PromptTokens     int
	CachedTokens     int
	CompletionTokens int
	TotalTokens      int
	ToolCalls        int
	ToolErrors       int
	AvgToolMs        float64
}

// TaskResult 记录单道 Eval 任务的完整评测结果。
type TaskResult struct {
	Task        TaskSpec
	Passed      bool
	FailureInfo string
	Coverage    float64
	HasCoverage bool
	Duration    time.Duration
	Metrics     RunMetrics
}

var coveragePattern = regexp.MustCompile(`coverage:\s+([0-9]+(?:\.[0-9]+)?)%\s+of\s+statements`)

func main() {
	os.Exit(run())
}

func run() int {
	tasksDir := flag.String("tasks-dir", filepath.Join("eval", "tasks"), "Eval 任务集根目录")
	filter := flag.String("filter", "", "仅运行名称包含指定子串的任务")
	maxSteps := flag.Int("max-steps", 15, "传给 graft --max-steps 的单轮最大步数")
	timeout := flag.Duration("timeout", 180*time.Second, "单个任务允许的最大执行时长")
	graftBin := flag.String("graft-bin", "", "已编译好的 graft 可执行文件路径（留空则自动临时编译）")
	outputPath := flag.String("output", "", "可选：将 Markdown 评测报告写入指定文件")
	flag.Parse()

	loadDotEnvIfUnset(".env")
	if os.Getenv("GRAFT_API_KEY") == "" {
		fmt.Fprintln(os.Stderr, "错误: GRAFT_API_KEY 为空，请先在 .env 或环境变量中配置")
		return 1
	}

	tasks, err := loadTasks(*tasksDir, *filter)
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: 加载任务失败: %v\n", err)
		return 1
	}
	if len(tasks) == 0 {
		fmt.Fprintln(os.Stderr, "错误: 未找到匹配的 Eval 任务")
		return 1
	}

	binPath := *graftBin
	if binPath == "" {
		tmpBuildDir, err := os.MkdirTemp("", "graft-eval-bin-*")
		if err != nil {
			fmt.Fprintf(os.Stderr, "错误: 创建临时编译目录失败: %v\n", err)
			return 1
		}
		defer os.RemoveAll(tmpBuildDir)

		binName := "graft"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		binPath = filepath.Join(tmpBuildDir, binName)
		fmt.Println("[Eval] 正在编译最新 graft 二进制...")
		buildCmd := exec.Command("go", "build", "-o", binPath, "./cmd/graft")
		if out, err := buildCmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "错误: 编译 graft 失败: %v\n%s\n", err, string(out))
			return 1
		}
	} else {
		absBin, err := filepath.Abs(binPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "错误: 解析 graft-bin 路径失败: %v\n", err)
			return 1
		}
		binPath = absBin
	}

	results := make([]TaskResult, 0, len(tasks))
	for i, task := range tasks {
		fmt.Printf("[Eval %d/%d] 运行任务 %s (%s)...\n", i+1, len(tasks), task.Name, task.Category)
		res := runSingleTask(binPath, task, *maxSteps, *timeout)
		status := "PASS"
		if !res.Passed {
			status = "FAIL"
		}
		fmt.Printf("  -> %s | 耗时 %.1fs | 步数 %d | Tokens %d (Cache %d) | 工具 %d/%d 成功",
			status, res.Duration.Seconds(), res.Metrics.Steps,
			res.Metrics.TotalTokens, res.Metrics.CachedTokens,
			res.Metrics.ToolCalls-res.Metrics.ToolErrors, res.Metrics.ToolCalls)
		if res.HasCoverage {
			fmt.Printf(" | 覆盖率 %.1f%%", res.Coverage)
		}
		fmt.Println()
		if !res.Passed && res.FailureInfo != "" {
			fmt.Printf("     原因: %s\n", res.FailureInfo)
		}
		results = append(results, res)
	}

	model := os.Getenv("GRAFT_MODEL")
	for _, r := range results {
		if r.Metrics.Model != "" {
			model = r.Metrics.Model
			break
		}
	}
	report := formatMarkdownReport(model, results)
	fmt.Println()
	fmt.Println(report)

	if *outputPath != "" {
		if err := os.MkdirAll(filepath.Dir(*outputPath), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "错误: 创建报告目录失败: %v\n", err)
			return 1
		}
		if err := os.WriteFile(*outputPath, []byte(report), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "错误: 写入报告失败: %v\n", err)
			return 1
		}
		fmt.Printf("[Eval] 评测报告已保存至 %s\n", *outputPath)
	}

	for _, r := range results {
		if !r.Passed {
			return 1
		}
	}
	return 0
}

// runSingleTask 在独立临时工作区中执行单道 Eval 任务，并完成防篡改校验、go test 判分与 SQLite 指标采集。
func runSingleTask(graftBin string, task TaskSpec, maxSteps int, timeout time.Duration) TaskResult {
	res := TaskResult{Task: task}

	workDir, err := os.MkdirTemp("", "graft-eval-task-*")
	if err != nil {
		res.FailureInfo = fmt.Sprintf("创建临时工作区失败: %v", err)
		return res
	}
	defer os.RemoveAll(workDir)

	if err := copyDir(task.Dir, workDir); err != nil {
		res.FailureInfo = fmt.Sprintf("复制任务目录失败: %v", err)
		return res
	}
	// 删除临时目录中的 task.json，避免把评测元数据暴露给被测 Agent
	_ = os.Remove(filepath.Join(workDir, "task.json"))

	protectedHashes, err := hashProtectedFiles(workDir, task.ProtectedFiles)
	if err != nil {
		res.FailureInfo = fmt.Sprintf("计算受保护文件哈希失败: %v", err)
		return res
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	graftCmd := exec.CommandContext(
		ctx,
		graftBin,
		"-p", task.Prompt,
		"--auto-approve",
		"--max-steps", strconv.Itoa(maxSteps),
	)
	graftCmd.Dir = workDir
	graftCmd.Env = os.Environ()
	graftOut, graftErr := graftCmd.CombinedOutput()
	res.Duration = time.Since(start)

	// 无论 graft 是否报错退出，先尽量采集 .graft/graft.db 中的运行指标
	dbPath := filepath.Join(workDir, ".graft", "graft.db")
	if metrics, mErr := collectMetrics(dbPath); mErr == nil {
		res.Metrics = metrics
	}

	if graftErr != nil {
		if ctx.Err() == context.DeadlineExceeded {
			res.FailureInfo = fmt.Sprintf("graft 执行超时（>%s）", timeout)
		} else {
			res.FailureInfo = fmt.Sprintf("graft 异常退出: %v (%s)", graftErr, compactSnippet(string(graftOut), 160))
		}
		return res
	}

	if err := verifyProtectedFiles(workDir, protectedHashes); err != nil {
		res.FailureInfo = err.Error()
		return res
	}

	testArgs := task.TestArgs
	if len(testArgs) == 0 {
		testArgs = []string{"./..."}
	}
	testCtx, testCancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer testCancel()

	cmdArgs := append([]string{"test"}, testArgs...)
	testCmd := exec.CommandContext(testCtx, "go", cmdArgs...)
	testCmd.Dir = workDir
	testOut, testErr := testCmd.CombinedOutput()
	testOutStr := string(testOut)

	if cov, ok := parseCoverage(testOutStr); ok {
		res.Coverage = cov
		res.HasCoverage = true
	}

	if testErr != nil {
		res.FailureInfo = fmt.Sprintf("go test 失败: %s", compactSnippet(testOutStr, 200))
		return res
	}

	if task.MinCoverage > 0 {
		if strings.Contains(testOutStr, "[no test files]") || !res.HasCoverage {
			res.FailureInfo = "未检测到有效测试文件或覆盖率输出"
			return res
		}
		if res.Coverage < task.MinCoverage {
			res.FailureInfo = fmt.Sprintf("语句覆盖率 %.1f%% 低于要求 %.1f%%", res.Coverage, task.MinCoverage)
			return res
		}
	}

	res.Passed = true
	return res
}

// loadTasks 按目录名称顺序加载所有包含 task.json 的评测任务。
func loadTasks(tasksDir, filter string) ([]TaskSpec, error) {
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	var tasks []TaskSpec
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		taskDir := filepath.Join(tasksDir, entry.Name())
		raw, err := os.ReadFile(filepath.Join(taskDir, "task.json"))
		if err != nil {
			return nil, fmt.Errorf("读取 %s/task.json 失败: %w", entry.Name(), err)
		}
		var spec TaskSpec
		if err := json.Unmarshal(raw, &spec); err != nil {
			return nil, fmt.Errorf("解析 %s/task.json 失败: %w", entry.Name(), err)
		}
		if spec.Name == "" {
			spec.Name = entry.Name()
		}
		spec.Dir = taskDir
		if filter != "" && !strings.Contains(spec.Name, filter) {
			continue
		}
		tasks = append(tasks, spec)
	}
	return tasks, nil
}

// copyDir 递归复制源目录到目标目录，跳过 .git 和 .graft。
func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == ".graft") {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(path, target)
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, in)
	return err
}

func hashProtectedFiles(workDir string, relPaths []string) (map[string]string, error) {
	hashes := make(map[string]string, len(relPaths))
	for _, rel := range relPaths {
		data, err := os.ReadFile(filepath.Join(workDir, rel))
		if err != nil {
			return nil, fmt.Errorf("读取受保护文件 %s 失败: %w", rel, err)
		}
		sum := sha256.Sum256(data)
		hashes[rel] = hex.EncodeToString(sum[:])
	}
	return hashes, nil
}

func verifyProtectedFiles(workDir string, expected map[string]string) error {
	for rel, wantHash := range expected {
		data, err := os.ReadFile(filepath.Join(workDir, rel))
		if err != nil {
			return fmt.Errorf("受保护文件 %s 缺失或无法读取: %w", rel, err)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != wantHash {
			return fmt.Errorf("检测到受保护文件 %s 被修改（不允许篡改判分文件）", rel)
		}
	}
	return nil
}

func parseCoverage(output string) (float64, bool) {
	matches := coveragePattern.FindStringSubmatch(output)
	if len(matches) < 2 {
		return 0, false
	}
	val, err := strconv.ParseFloat(matches[1], 64)
	if err != nil {
		return 0, false
	}
	return val, true
}

// collectMetrics 从隔离沙箱生成的 .graft/graft.db 中提取会话 Token、推理步数与工具统计指标。
func collectMetrics(dbPath string) (RunMetrics, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return RunMetrics{}, err
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return RunMetrics{}, err
	}
	defer st.Close()

	sessions, err := st.ListSessions(1)
	if err != nil || len(sessions) == 0 {
		return RunMetrics{}, fmt.Errorf("未读取到会话记录: %w", err)
	}
	sess := sessions[0]
	metrics := RunMetrics{
		Model:            sess.Model,
		PromptTokens:     sess.PromptTokens,
		CachedTokens:     sess.CachedTokens,
		CompletionTokens: sess.CompletionTokens,
		TotalTokens:      sess.TotalTokens,
	}

	if msgs, err := st.LoadActiveMessages(sess.ID); err == nil {
		for _, m := range msgs {
			if m.Role == "assistant" {
				metrics.Steps++
			}
		}
	}

	if toolStats, err := st.GetToolStats(sess.ID); err == nil {
		var weightedDuration float64
		for _, ts := range toolStats {
			metrics.ToolCalls += ts.CallCount
			metrics.ToolErrors += ts.ErrorCount
			weightedDuration += float64(ts.CallCount) * ts.AvgDurationMs
		}
		if metrics.ToolCalls > 0 {
			metrics.AvgToolMs = weightedDuration / float64(metrics.ToolCalls)
		}
	}

	return metrics, nil
}

// formatMarkdownReport 将全部任务的 Eval 结果汇总为 Markdown 表格与总体量化指标。
func formatMarkdownReport(model string, results []TaskResult) string {
	var b strings.Builder
	b.WriteString("## Graft Automated Eval Report\n\n")
	if model != "" {
		fmt.Fprintf(&b, "- **Model**: `%s`\n", model)
	}
	fmt.Fprintf(&b, "- **Platform**: `%s/%s`\n", runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(&b, "- **Run Time**: `%s`\n\n", time.Now().Format("2006-01-02 15:04:05"))

	b.WriteString("| 任务 | 类型 | 结果 | 步数 | 耗时 | Prompt / Cached Tokens | 工具成功/总数 | 备注 |\n")
	b.WriteString("| :--- | :--- | :---: | :---: | :---: | :---: | :---: | :--- |\n")

	var (
		passedCount   int
		totalSteps    int
		totalDuration time.Duration
		totalPrompt   int
		totalCached   int
		totalTokens   int
		totalTools    int
		totalToolErrs int
		weightedMs    float64
	)

	for _, r := range results {
		status := "FAIL"
		if r.Passed {
			status = "PASS"
			passedCount++
		}
		totalSteps += r.Metrics.Steps
		totalDuration += r.Duration
		totalPrompt += r.Metrics.PromptTokens
		totalCached += r.Metrics.CachedTokens
		totalTokens += r.Metrics.TotalTokens
		totalTools += r.Metrics.ToolCalls
		totalToolErrs += r.Metrics.ToolErrors
		weightedMs += float64(r.Metrics.ToolCalls) * r.Metrics.AvgToolMs

		note := "-"
		if !r.Passed && r.FailureInfo != "" {
			note = strings.ReplaceAll(r.FailureInfo, "|", "/")
		} else if r.HasCoverage {
			note = fmt.Sprintf("覆盖率 %.1f%%", r.Coverage)
		}

		fmt.Fprintf(&b, "| `%s` | %s | **%s** | %d | %.1fs | %d / %d | %d / %d | %s |\n",
			r.Task.Name,
			r.Task.Category,
			status,
			r.Metrics.Steps,
			r.Duration.Seconds(),
			r.Metrics.PromptTokens,
			r.Metrics.CachedTokens,
			r.Metrics.ToolCalls-r.Metrics.ToolErrors,
			r.Metrics.ToolCalls,
			note,
		)
	}

	n := len(results)
	passRate := 0.0
	avgSteps := 0.0
	if n > 0 {
		passRate = float64(passedCount) * 100 / float64(n)
		avgSteps = float64(totalSteps) / float64(n)
	}
	cacheRate := 0.0
	if totalPrompt > 0 {
		cacheRate = float64(totalCached) * 100 / float64(totalPrompt)
	}
	toolSuccessRate := 100.0
	avgToolMs := 0.0
	if totalTools > 0 {
		toolSuccessRate = float64(totalTools-totalToolErrs) * 100 / float64(totalTools)
		avgToolMs = weightedMs / float64(totalTools)
	}

	b.WriteString("\n### Summary\n\n")
	fmt.Fprintf(&b, "- **Pass Rate**: `%d / %d` (%.1f%%)\n", passedCount, n, passRate)
	fmt.Fprintf(&b, "- **Avg Steps**: `%.2f`\n", avgSteps)
	fmt.Fprintf(&b, "- **Total Duration**: `%.1fs`\n", totalDuration.Seconds())
	fmt.Fprintf(&b, "- **Total Tokens**: `%d` (Prompt: `%d`, Cached: `%d`, Cache Hit Rate: `%.1f%%`)\n",
		totalTokens, totalPrompt, totalCached, cacheRate)
	fmt.Fprintf(&b, "- **Tool Calls**: `%d / %d` succeeded (`%.1f%%`, avg `%.1f ms`/call)\n",
		totalTools-totalToolErrs, totalTools, toolSuccessRate, avgToolMs)

	return b.String()
}

func compactSnippet(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "..."
}

// loadDotEnvIfUnset 从 .env 读取配置，仅填充当前进程尚未设置的环境变量。
func loadDotEnvIfUnset(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if os.Getenv(key) == "" {
			_ = os.Setenv(key, val)
		}
	}
}
