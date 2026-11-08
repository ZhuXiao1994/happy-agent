package service

import "bench/storage"

type Service struct {
	store storage.Store
}

func New() *Service {
	return &Service{store: storage.NewMemory()}
}

func (s *Service) Put(k, v string) error {
	return s.store.Set(k, v)
}

func (s *Service) Lookup(k string) (string, bool) {
	return s.store.Get(k)
}
