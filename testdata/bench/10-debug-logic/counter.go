package bench

type Counter struct {
	n int
}

func (c *Counter) Increment() {
	c.n++
}

func (c *Counter) Value() int {
	return c.n
}
