package storage

import "errors"

var ErrNotFound = errors.New("not found")

type MemoryStore struct {
	data map[string]string
}

func NewMemory() *MemoryStore {
	return &MemoryStore{data: map[string]string{}}
}

func (m *MemoryStore) Set(k, v string) error {
	m.data[k] = v
	return nil
}

func (m *MemoryStore) Get(k string) (string, bool) {
	v, ok := m.data[k]
	return v, ok
}

func (m *MemoryStore) All() map[string]string {
	out := map[string]string{}
	for k, v := range m.data {
		out[k] = v
	}
	return out
}
