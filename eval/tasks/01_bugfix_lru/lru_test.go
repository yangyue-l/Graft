package lru

import "testing"

func TestLRUUpdateRefreshesRecency(t *testing.T) {
	c := New(2)
	c.Put("a", "1")
	c.Put("b", "2")
	// 更新已存在的键 "a" 后，"a" 应变为最近使用，"b" 成为最久未使用
	c.Put("a", "10")
	c.Put("c", "3")

	if got, ok := c.Get("a"); !ok || got != "10" {
		t.Fatalf("期望键 a 保留且值为 10，实际 got=(%q, %v)", got, ok)
	}
	if _, ok := c.Get("b"); ok {
		t.Fatalf("期望最久未使用的键 b 被淘汰，但仍然存在")
	}
	if got, ok := c.Get("c"); !ok || got != "3" {
		t.Fatalf("期望键 c 存在且值为 3，实际 got=(%q, %v)", got, ok)
	}
}

func TestLRUZeroOrNegativeCapacity(t *testing.T) {
	for _, capVal := range []int{0, -3} {
		c := New(capVal)
		c.Put("k", "v")
		if c.Len() != 0 {
			t.Fatalf("cap=%d 时不应存入任何元素，got Len=%d", capVal, c.Len())
		}
		if _, ok := c.Get("k"); ok {
			t.Fatalf("cap=%d 时不应查到任何元素", capVal)
		}
	}
}

func TestLRUGetRefreshesRecency(t *testing.T) {
	c := New(2)
	c.Put("x", "1")
	c.Put("y", "2")
	if got, ok := c.Get("x"); !ok || got != "1" {
		t.Fatalf("Get(x) 失败: (%q, %v)", got, ok)
	}
	c.Put("z", "3")
	if _, ok := c.Get("y"); ok {
		t.Fatalf("期望键 y 被淘汰")
	}
	if _, ok := c.Get("x"); !ok {
		t.Fatalf("期望键 x 被保留")
	}
}
