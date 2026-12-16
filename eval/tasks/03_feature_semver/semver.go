package semver

import "errors"

// Version 表示语义化版本号 MAJOR.MINOR.PATCH。
type Version struct {
	Major int
	Minor int
	Patch int
}

// Parse 解析语义化版本号字符串（允许可选的单个前导 'v'，例如 "v1.2.3" 或 "1.2.3"）。
// 规则：
//   - 必须恰好包含 3 段非负十进制整数（不允许前导加减号、空格或空段）
//   - 除 "0" 外，不允许前导零（例如 "01.2.3" 非法）
//   - 不合法时返回非 nil error
func Parse(s string) (Version, error) {
	return Version{}, errors.New("not implemented")
}

// Compare 比较两个版本号大小：a < b 返回 -1，a == b 返回 0，a > b 返回 1。
func Compare(a, b Version) int {
	return 0
}
