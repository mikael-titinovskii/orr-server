package loop

import "encoding/json"

// mustJSON renders text as a JSON string literal, panicking on an impossible
// marshalling error.
func mustJSON(text string) string {
	encoded, err := json.Marshal(text)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}
