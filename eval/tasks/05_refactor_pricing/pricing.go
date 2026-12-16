package pricing

import "fmt"

// QuotePrice 根据小计金额（单位：分）与会员等级计算折后应付金额（单位：分）。
func QuotePrice(subtotalCents int, tier string) (int, error) {
	if subtotalCents < 0 {
		return 0, fmt.Errorf("金额不能为负数: %d", subtotalCents)
	}
	var discount int
	switch tier {
	case "", "regular":
		discount = 0
	case "silver":
		discount = subtotalCents * 5 / 100
	case "gold":
		discount = subtotalCents * 10 / 100
	default:
		return 0, fmt.Errorf("未知会员等级: %s", tier)
	}
	return subtotalCents - discount, nil
}
