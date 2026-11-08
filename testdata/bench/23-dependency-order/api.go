package bench

import "encoding/json"

func Marshal(u User) ([]byte, error) {
	return json.Marshal(map[string]any{
		"name": u.Name,
	})
}
