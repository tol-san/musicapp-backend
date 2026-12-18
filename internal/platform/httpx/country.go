package httpx

import (
	"net/http"
	"strings"
)

// Country accepts two ASCII letters, normalized for storage and chart cache keys.
func Country(value string) (string, bool) {
	if len(value) != 2 {
		return "", false
	}
	value = strings.ToUpper(value)
	return value, len(value) == 2 && value[0] >= 'A' && value[0] <= 'Z' && value[1] >= 'A' && value[1] <= 'Z'
}

func Market(w http.ResponseWriter, r *http.Request) (string, bool) {
	values, ok := r.URL.Query()["country"]
	if !ok {
		return "", true
	}
	market, ok := Country(values[0])
	if !ok || len(values) != 1 {
		Error(w, 400, "country must be a two-letter code")
		return "", false
	}
	return market, true
}
