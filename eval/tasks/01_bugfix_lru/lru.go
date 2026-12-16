package lru

import "container/list"

type entry struct {
	key   string
	value string
}

// Cache 是一个定容 LRU 缓存，最近访问或写入的键排在链表头部，淘汰时移除尾部最久未使用的键。
type Cache struct {
	cap   int
	list  *list.List
	items map[string]*list.Element
}

// New 创建一个容量为 cap 的 LRU 缓存。
func New(cap int) *Cache {
	return &Cache{
		cap:   cap,
		list:  list.New(),
		items: make(map[string]*list.Element),
	}
}

// Get 查找键对应的值，若存在则刷新为最近使用并返回 (val, true)。
func (c *Cache) Get(key string) (string, bool) {
	elem, ok := c.items[key]
	if !ok {
		return "", false
	}
	c.list.MoveToFront(elem)
	return elem.Value.(*entry).value, true
}

// Put 写入或更新键值对；若容量已满则淘汰最久未使用的键。
func (c *Cache) Put(key, value string) {
	if elem, ok := c.items[key]; ok {
		elem.Value.(*entry).value = value
		return
	}

	elem := c.list.PushFront(&entry{key: key, value: value})
	c.items[key] = elem

	if c.list.Len() > c.cap {
		oldest := c.list.Back()
		if oldest != nil {
			c.list.Remove(oldest)
			delete(c.items, oldest.Value.(*entry).key)
		}
	}
}

// Len 返回当前缓存中的元素数量。
func (c *Cache) Len() int {
	return c.list.Len()
}
