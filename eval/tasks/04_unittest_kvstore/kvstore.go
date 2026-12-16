package kvstore

import (
	"sync"
	"time"
)

type item struct {
	value     string
	expiresAt time.Time // 零值表示永不过期
}

// Store 是一个支持键级 TTL 的并发安全内存键值存储。
type Store struct {
	mu      sync.RWMutex
	data    map[string]item
	nowFunc func() time.Time
}

// New 创建 Store 实例；nowFunc 为 nil 时默认使用 time.Now。
func New(nowFunc func() time.Time) *Store {
	if nowFunc == nil {
		nowFunc = time.Now
	}
	return &Store{
		data:    make(map[string]item),
		nowFunc: nowFunc,
	}
}

// Set 写入键值对；ttl <= 0 表示永不过期。
func (s *Store) Set(key, value string, ttl time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var exp time.Time
	if ttl > 0 {
		exp = s.nowFunc().Add(ttl)
	}
	s.data[key] = item{value: value, expiresAt: exp}
}

// Get 查询键值；若键不存在或已过期则返回 ("", false)。
func (s *Store) Get(key string) (string, bool) {
	s.mu.RLock()
	it, ok := s.data[key]
	now := s.nowFunc()
	s.mu.RUnlock()

	if !ok {
		return "", false
	}
	if !it.expiresAt.IsZero() && !now.Before(it.expiresAt) {
		return "", false
	}
	return it.value, true
}

// Delete 删除指定键，返回该键删除前是否存在。
func (s *Store) Delete(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.data[key]; !ok {
		return false
	}
	delete(s.data, key)
	return true
}

// Len 返回当前未过期的键数量。
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := s.nowFunc()
	count := 0
	for _, it := range s.data {
		if it.expiresAt.IsZero() || now.Before(it.expiresAt) {
			count++
		}
	}
	return count
}

// PurgeExpired 清理所有已过期的键，返回本次清理的条目数。
func (s *Store) PurgeExpired() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.nowFunc()
	removed := 0
	for k, it := range s.data {
		if !it.expiresAt.IsZero() && !now.Before(it.expiresAt) {
			delete(s.data, k)
			removed++
		}
	}
	return removed
}
