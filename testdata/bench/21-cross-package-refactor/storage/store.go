package storage

type Store interface {
	Set(k, v string) error
	Get(k string) (string, bool)
	All() map[string]string
}
