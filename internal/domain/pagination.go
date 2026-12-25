package domain

// Page sizes shared by every paginated list endpoint.
const (
	// DefaultPerPage is used when the caller gives no page size, or one
	// below 1.
	DefaultPerPage = 20
	// MaxPerPage is the largest page any list endpoint returns.
	MaxPerPage = 100
	// MaxSearchLength is the longest search text (in characters) a list
	// endpoint accepts; a longer one is refused with 400.
	MaxSearchLength = 200
)

// ClampPerPage normalises a requested page size. A missing or non-positive
// size gets the default; an oversized one is reduced to MaxPerPage. Replacing
// an oversized request with the default instead (the previous behaviour) made
// a client asking for 200 rows silently receive 20 and believe it had them
// all; clamping keeps the response as close to the request as allowed, and
// total/total_pages tell the client to keep paging.
func ClampPerPage(perPage int) int {
	if perPage < 1 {
		return DefaultPerPage
	}
	if perPage > MaxPerPage {
		return MaxPerPage
	}
	return perPage
}
