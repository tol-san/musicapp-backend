package auth

import (
	"net/http"
	"strings"

	"musicapp/internal/platform/httpx"
)

// RequireAdmin must run AFTER RequireAuth.
func RequireAdmin(adminEmails []string) func(http.Handler) http.Handler {
	set := map[string]bool{}
	for _, e := range adminEmails {
		set[strings.ToLower(strings.TrimSpace(e))] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !set[strings.ToLower(UserFrom(r.Context()).Email)] {
				httpx.Error(w, 403, "forbidden")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
