package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"awasgempa/backend/internal/quake"
)

// apiError is a typed, public-safe error. Messages are fixed strings or
// sanitized parser messages; driver errors never reach it.
type apiError struct {
	status     int
	code       string
	message    string
	fields     map[string]string
	retryAfter int // seconds, 0 = omit
}

type errBody struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

type errEnvelope struct {
	Error     errBody `json:"error"`
	RequestID string  `json:"request_id"`
}

type envelope struct {
	Data any `json:"data"`
	Meta any `json:"meta"`
}

type emptyMeta struct{}

const statusClientClosed = 499

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		status = http.StatusInternalServerError
		b = []byte(`{"error":{"code":"internal_error","message":"internal error"}}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func writeAPIError(w http.ResponseWriter, requestID string, e apiError) {
	if sw, ok := w.(*statusWriter); ok {
		sw.code = e.code
	}
	if e.retryAfter > 0 {
		w.Header().Set("Retry-After", itoa(e.retryAfter))
	}
	writeJSON(w, e.status, errEnvelope{
		Error:     errBody{Code: e.code, Message: e.message, Fields: e.fields},
		RequestID: requestID,
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func errInternal() apiError {
	return apiError{status: http.StatusInternalServerError, code: "internal_error", message: "internal error"}
}

func errBadQuery(field, msg string) apiError {
	e := apiError{status: http.StatusBadRequest, code: "invalid_query", message: "invalid query parameters"}
	if field != "" {
		e.fields = map[string]string{field: msg}
	}
	return e
}

func errNotFound() apiError {
	return apiError{status: http.StatusNotFound, code: "not_found", message: "resource not found"}
}

// cleanText removes control characters and bounds length so parser text can
// be echoed to the caller safely.
func cleanText(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= max {
			break
		}
		if r == utf8.RuneError || r < 0x20 || r == 0x7f {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

func cleanField(s string) string {
	if s == "" || len(s) > 64 {
		return "query"
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return "query"
		}
	}
	return s
}

func asQueryError(err error) (quake.QueryError, bool) {
	for err != nil {
		var v any = err
		switch x := v.(type) {
		case *quake.QueryError:
			if x != nil {
				return *x, true
			}
		case quake.QueryError:
			return x, true
		}
		err = errors.Unwrap(err)
	}
	return quake.QueryError{}, false
}

// queryError classifies parser failures into 400 envelopes.
func queryError(err error) apiError {
	qe, ok := asQueryError(err)
	if !ok {
		return errBadQuery("", "")
	}
	code := "invalid_query"
	if qe.Code == "invalid_cursor" {
		code = "invalid_cursor"
	}
	msg := cleanText(qe.Message, 200)
	if msg == "" {
		msg = "invalid value"
	}
	e := apiError{status: http.StatusBadRequest, code: code, message: "invalid query parameters"}
	if code == "invalid_cursor" {
		e.message = "invalid cursor"
	}
	if qe.Field != "" {
		e.fields = map[string]string{cleanField(qe.Field): msg}
	}
	return e
}

func cursorError(err error) apiError {
	e := queryError(err)
	e.code = "invalid_cursor"
	e.message = "invalid cursor"
	if len(e.fields) == 0 {
		e.fields = map[string]string{"cursor": "does not match the request"}
	}
	return e
}

// storeError maps store/context failures to public errors. ctx is the route
// context so cancellation and deadline can be told apart.
func storeError(err error, ctx context.Context) apiError {
	switch {
	case errors.Is(ctx.Err(), context.Canceled), errors.Is(err, context.Canceled):
		return apiError{status: statusClientClosed, code: "client_closed_request", message: "request cancelled"}
	case errors.Is(err, quake.ErrNotFound):
		return errNotFound()
	case errors.Is(err, quake.ErrTimeout), errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
		return apiError{status: http.StatusGatewayTimeout, code: "query_timeout", message: "query exceeded its time budget"}
	case errors.Is(err, quake.ErrUnavailable):
		return apiError{status: http.StatusServiceUnavailable, code: "db_unavailable", message: "database unavailable"}
	case errors.Is(err, quake.ErrInvalidCatalogue):
		return errInvalidCatalogue()
	default:
		return errInternal()
	}
}

func errInvalidCatalogue() apiError {
	return apiError{status: http.StatusInternalServerError, code: "invalid_catalogue_data", message: "catalogue data is invalid"}
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
