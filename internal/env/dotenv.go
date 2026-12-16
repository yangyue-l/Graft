package env

import (
	"os"
	"strings"
)

// LoadIfUnset 从 .env 文件读取 KEY=VALUE 并填充当前进程中尚未设置的环境变量。
// 外部已导出的环境变量优先级高于 .env，文件不存在时静默忽略。
func LoadIfUnset(path string) {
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
		if key == "" {
			continue
		}
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if os.Getenv(key) == "" {
			_ = os.Setenv(key, val)
		}
	}
}
