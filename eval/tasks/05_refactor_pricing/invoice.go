package pricing

import "fmt"

// Invoice 描述订单结算明细（金额单位均为分）。
type Invoice struct {
	SubtotalCents int
	DiscountCents int
	TotalCents    int
	Tier          string
}

// BuildInvoice 根据商品金额列表与会员等级生成结算单。
func BuildInvoice(itemCents []int, tier string) (Invoice, error) {
	subtotal := 0
	for _, price := range itemCents {
		if price < 0 {
			return Invoice{}, fmt.Errorf("商品金额不能为负数: %d", price)
		}
		subtotal += price
	}

	var discount int
	switch tier {
	case "", "regular":
		discount = 0
	case "silver":
		discount = subtotal * 5 / 100
	case "gold":
		discount = subtotal * 10 / 100
	default:
		return Invoice{}, fmt.Errorf("未知会员等级: %s", tier)
	}

	return Invoice{
		SubtotalCents: subtotal,
		DiscountCents: discount,
		TotalCents:    subtotal - discount,
		Tier:          tier,
	}, nil
}
