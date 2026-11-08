package bench

type Cache struct {
	data map[string]string
}

func NewCache() *Cache {
	return &Cache{data: map[string]string{}}
}

func (c *Cache) Set(k, v string) {
	c.data[k] = v
}

func (c *Cache) Get(k string) string {
	return c.data[k]
}
