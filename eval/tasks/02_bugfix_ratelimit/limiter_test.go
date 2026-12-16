package ratelimit

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTokenBucketCapacityCapAfterIdle(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tb := New(10, 3, func() time.Time { return now })

	// 长时间空闲后，令牌数不得超过桶容量 3
	now = now.Add(10 * time.Second)
	allowed := 0
	for i := 0; i < 10; i++ {
		if tb.Allow() {
			allowed++
		}
	}
	if allowed != 3 {
		t.Fatalf("空闲 10s 后最多只能突发放行 capacity=3 次，实际放行 %d 次", allowed)
	}

	// 再推进 0.2s（速率 10/s -> 补回 2 个令牌）
	now = now.Add(200 * time.Millisecond)
	allowed = 0
	for i := 0; i < 5; i++ {
		if tb.Allow() {
			allowed++
		}
	}
	if allowed != 2 {
		t.Fatalf("经过 200ms 应精确补充 2 个令牌，实际放行 %d 次", allowed)
	}
}

func TestTokenBucketConcurrentAllow(t *testing.T) {
	fixedNow := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tb := New(0, 50, func() time.Time { return fixedNow })

	var allowed atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if tb.Allow() {
					allowed.Add(1)
				}
			}
		}()
	}
	wg.Wait()

	if got := allowed.Load(); got != 50 {
		t.Fatalf("200 次并发请求在容量 50、速率 0 时应恰好放行 50 次，实际 %d 次", got)
	}
}
