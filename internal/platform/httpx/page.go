package httpx

import (
	"net/http"
	"strconv"
)

// Page reads a bounded page size and a zero-based offset.
func Page(w http.ResponseWriter, r *http.Request) (limit, offset int, ok bool) {
	q := r.URL.Query()
	limit = 20
	var err error
	if q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
	}
	if err != nil || limit < 1 || limit > 100 {
		Error(w, 400, "limit must be between 1 and 100")
		return
	}
	if q.Has("offset") {
		offset, err = strconv.Atoi(q.Get("offset"))
	}
	if err != nil || offset < 0 {
		Error(w, 400, "offset must be a nonnegative integer")
		return
	}
	return limit, offset, true
}
