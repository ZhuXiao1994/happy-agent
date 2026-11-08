package bench

type Service struct {
	store *Store
}

func NewService(s *Store) *Service {
	return &Service{store: s}
}

func (s *Service) Save(k, v string) {
	s.store.Set(k, v)
}
