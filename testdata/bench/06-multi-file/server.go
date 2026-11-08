package bench

import "fmt"

func UserURL(base, id string) string {
	return base + "/users/" + id
}

func PostURL(base, id string) string {
	return fmt.Sprintf("%s/posts/%s", base, id)
}
