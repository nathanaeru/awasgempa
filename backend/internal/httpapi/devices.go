package httpapi

import "net/http"

// devices is the uniformly disabled notification route. It never reads the
// body, never touches the store, and never echoes the path parameter, so it
// has no side effects whatever the input.
func (a *API) devices(c *call) {
	a.fail(c, apiError{
		status:  http.StatusServiceUnavailable,
		code:    "notifications_disabled",
		message: "notifications are disabled",
	})
}
