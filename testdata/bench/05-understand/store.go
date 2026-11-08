package bench

// Store 是内存键值存储
type Store struct {
	data map[string]string
}

func NewStore() *Store {
	return &Store{data: map[string]string{}}
}

func (s *Store) Set(k, v string) {
	s.data[k] = v
}

func (s *Store) Get(k string) string {
	return s.data[k]
}
