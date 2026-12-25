package middleware

import "net/http"

// NoIndexValue is the X-Robots-Tag the API sends on every response.
const NoIndexValue = "noindex, nofollow, noarchive"

// NoIndex marks every response as not for search engines: BurnerByte is
// self-hosted software and no instance, its API, the OpenAPI viewer, health,
// metrics or signed download links, should ever appear in search results.
// It is a header rather than a robots.txt rule because a crawler that is
// told not to fetch a URL never sees the noindex, and can still list the
// bare URL from links elsewhere.
func NoIndex(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", NoIndexValue)
		next.ServeHTTP(w, r)
	})
}
