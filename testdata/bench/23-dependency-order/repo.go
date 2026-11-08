package bench

import "strconv"

func Save(u User) string {
	return u.Name
}

func Load(s string) User {
	return User{Name: s}
}

var _ = strconv.Itoa
