package ratelimit

import "time"

// TokenBucket 是一个按固定速率补充令牌的并发安全令牌桶限流器。
type TokenBucket struct {
	rate     float64 // 每秒补充的令牌数
	capacity float64 // 桶最大容量
	tokens   float64 // 当前可用令牌数
	last     time.Time
	nowFunc  func() time.Time
}

// New 创建一个初始满桶的令牌桶限流器。
func New(ratePerSec, capacity float64, nowFunc func() time.Time) *TokenBucket {
	if nowFunc == nil {
		nowFunc = time.Now
	}
	return &TokenBucket{
		rate:     ratePerSec,
		capacity: capacity,
		tokens:   capacity,
		last:     nowFunc(),
		nowFunc:  nowFunc,
	}
}

// Allow 尝试消费 1 个令牌；若桶内令牌充足则返回 true，否则返回 false。
func (b *TokenBucket) Allow() bool {
	now := b.nowFunc()
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * b.rate
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens -= 1
	return true
}
