package middleware

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// QueryTimeoutCode is the error code of a request whose database work ran
// out of time.
const QueryTimeoutCode = "query_timeout"

// QueryTimeoutMessage is the error message of such a request.
const QueryTimeoutMessage = "The request took too long and was cancelled. Try again in a moment, or ask for less (a shorter range or fewer filters)."

// QueryTimeoutRetryAfter is the Retry-After, in seconds, of such a request.
const QueryTimeoutRetryAfter = 5

// QueryTimeoutError is the body of a 503 query_timeout response.
type QueryTimeoutError struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

// QueryTimeouts answers 503 query_timeout, with a Retry-After, instead of the
// server error a handler writes when one of the request's statements was
// cancelled because it ran out of time: by the pool's statement_timeout, or
// by the request's own deadline (a report's, see Reports). The statement is
// logged where it was cancelled (database.TrackTimeouts). A response that
// has already started (a streamed export) cannot change its status; it ends
// where it stopped.
func QueryTimeouts(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, flag := database.TrackTimeouts(r.Context())
		next.ServeHTTP(&timeoutWriter{ResponseWriter: w, flag: flag}, r.WithContext(ctx))
	})
}

// timeoutWriter replaces a server error answered after a statement ran out
// of time with the 503 query_timeout response.
type timeoutWriter struct {
	http.ResponseWriter
	flag     *database.TimeoutFlag
	wrote    bool
	replaced bool
}

func (w *timeoutWriter) WriteHeader(code int) {
	if w.wrote {
		return
	}
	w.wrote = true
	if code >= http.StatusInternalServerError && w.flag.TimedOut() {
		w.replaced = true
		WriteQueryTimeout(w.ResponseWriter)
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *timeoutWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.replaced {
		// The handler's own error body is dropped; the 503's is written.
		return len(b), nil
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the connection (write
// deadlines, flushing).
func (w *timeoutWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Flush passes flushes through, for streamed responses.
func (w *timeoutWriter) Flush() {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack passes WebSocket upgrades through.
func (w *timeoutWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := w.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("hijacking is not supported")
}

// WriteQueryTimeout answers 503 query_timeout with a Retry-After.
func WriteQueryTimeout(w http.ResponseWriter) {
	h := w.Header()
	h.Del("Content-Disposition")
	h.Del("Content-Length")
	h.Set("Content-Type", "application/json")
	h.Set("Retry-After", strconv.Itoa(QueryTimeoutRetryAfter))
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(QueryTimeoutError{Error: QueryTimeoutMessage, Code: QueryTimeoutCode})
}

// Reports runs a heavy read endpoint as a report: its statements go to the
// reports pool (database.ForReports, through a database.Router), and the
// whole request, waiting for a reports connection included, has timeout to
// finish its database work. A report that runs out of it answers 503
// query_timeout (with QueryTimeouts). The response then gets writeAllowance
// more to be written, beyond the server's write timeout if timeout is
// longer, so a report that finishes in time is not cut off while it is
// sent. A timeout of 0 sets no deadline.
func Reports(timeout, writeAllowance time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := database.ForReports(r.Context())
			if timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, timeout)
				defer cancel()
				// Best effort: a writer that cannot move its deadline keeps
				// the server's.
				_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout + writeAllowance))
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
