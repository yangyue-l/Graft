package pricing

import "testing"

func TestCalculateDiscount(t *testing.T) {
	tests := []struct {
		subtotal int
		tier     string
		want     int
		wantErr  bool
	}{
		{1000, "", 0, false},
		{1000, "regular", 0, false},
		{1000, "silver", 50, false},
		{1000, "gold", 100, false},
		{1000, "vip", 200, false},
		{0, "vip", 0, false},
		{-100, "gold", 0, true},
		{1000, "platinum", 0, true},
	}

	for _, tc := range tests {
		got, err := CalculateDiscount(tc.subtotal, tc.tier)
		if (err != nil) != tc.wantErr {
			t.Fatalf("CalculateDiscount(%d, %q) err=%v, wantErr=%v", tc.subtotal, tc.tier, err, tc.wantErr)
		}
		if !tc.wantErr && got != tc.want {
			t.Fatalf("CalculateDiscount(%d, %q) = %d, want %d", tc.subtotal, tc.tier, got, tc.want)
		}
	}
}

func TestQuotePriceAndInvoiceVIP(t *testing.T) {
	price, err := QuotePrice(2500, "vip")
	if err != nil {
		t.Fatalf("QuotePrice 失败: %v", err)
	}
	if price != 2000 {
		t.Fatalf("QuotePrice(2500, vip) = %d, want 2000", price)
	}

	inv, err := BuildInvoice([]int{1500, 1000}, "vip")
	if err != nil {
		t.Fatalf("BuildInvoice 失败: %v", err)
	}
	if inv.SubtotalCents != 2500 || inv.DiscountCents != 500 || inv.TotalCents != 2000 {
		t.Fatalf("BuildInvoice 结果异常: %+v", inv)
	}
}
