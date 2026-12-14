// Package httpapi implements the public HTTP API. It depends only on the
// quake.Store interface, the regions registry and the standard library.
package httpapi

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"awasgempa/backend/internal/evacuation"
	"awasgempa/backend/internal/quake"
	"awasgempa/backend/internal/regions"
)

const (
	routeTimeout   = 3 * time.Second
	readyTimeout   = 1 * time.Second
	maxConcurrent  = 8
	maxRawQueryLen = 8192
)

// Options configures New.
type Options struct {
	Store   quake.Store
	Push    *PushOptions
	Ready   func(context.Context) error
	Regions *regions.Registry
	// Evacuation is the rule engine behind /api/v1/risk. When nil the
	// embedded default rules are used.
	Evacuation *evacuation.Engine
	Origins    []string
	Logger     *slog.Logger
	Now        func() time.Time
}

type routeClass int

const (
	classNone  routeClass = iota // no limiter (health, ready, disabled routes)
	classCheap                   // per-IP rate only
	classQuery                   // per-IP rate + process concurrency cap
	classPush                    // independent push admission
)

type route struct {
	name    string // template; the only path-like string ever logged
	methods []string
	class   routeClass
	timeout time.Duration
	h       func(*call)
}

func (r *route) allows(m string) bool {
	for _, x := range r.methods {
		if x == m {
			return true
		}
	}
	return false
}

type call struct {
	w     http.ResponseWriter
	r     *http.Request
	id    string
	ctx   context.Context
	param string // raw (still escaped) path parameter
	route string // route template
}

// API is the http.Handler.
type API struct {
	store     quake.Store
	ready     func(context.Context) error
	reg       *regions.Registry
	eng       *evacuation.Engine
	origins   map[string]struct{}
	log       *slog.Logger
	now       func() time.Time
	lim       *limiter
	sem       chan struct{}
	pushLim   [4]*limiter
	pushSem   chan struct{}
	revokeSem chan struct{}

	invalidRows atomic.Int64

	exact            map[string]*route
	detail           *route
	device           *route
	push             *PushOptions
	pushSubscription *route
}

// New builds the handler.
func New(o Options) http.Handler {
	a := &API{
		store:     o.Store,
		push:      o.Push,
		ready:     o.Ready,
		reg:       o.Regions,
		eng:       o.Evacuation,
		log:       o.Logger,
		now:       o.Now,
		lim:       newLimiter(),
		sem:       make(chan struct{}, maxConcurrent),
		pushSem:   make(chan struct{}, maxConcurrent),
		revokeSem: make(chan struct{}, maxConcurrent),
	}
	for i := range a.pushLim {
		a.pushLim[i] = newLimiter()
	}
	if a.eng == nil {
		// The embedded rules are validated by tests; a nil engine only makes
		// /api/v1/risk answer 503 instead of crashing startup.
		a.eng, _ = evacuation.Default()
	}
	if a.log == nil {
		a.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if a.now == nil {
		a.now = time.Now
	}
	a.origins = make(map[string]struct{})
	for _, origin := range o.Origins {
		origin = strings.TrimSpace(origin)
		if origin == "" || origin == "*" || origin == "null" {
			continue
		}
		a.origins[origin] = struct{}{}
	}
	get := []string{http.MethodGet}
	a.exact = map[string]*route{
		"/health":                    {"/health", get, classNone, 0, a.health},
		"/ready":                     {"/ready", get, classNone, readyTimeout, a.readiness},
		"/api/v1/capabilities":       {"/api/v1/capabilities", get, classCheap, routeTimeout, a.capabilities},
		"/api/v1/push/config":        {"/api/v1/push/config", get, classPush, routeTimeout, a.pushConfig},
		"/api/v1/push/subscriptions": {"/api/v1/push/subscriptions", []string{http.MethodPost}, classPush, routeTimeout, a.pushReserve},
		"/api/v1/regions":            {"/api/v1/regions", get, classCheap, routeTimeout, a.regionList},
		"/api/v1/earthquakes":        {"/api/v1/earthquakes", get, classQuery, routeTimeout, a.list},
		"/api/v1/earthquakes/nearby": {"/api/v1/earthquakes/nearby", get, classQuery, routeTimeout, a.nearby},
		"/api/v1/risk":               {"/api/v1/risk", get, classQuery, routeTimeout, a.risk},
		"/api/v1/analytics/summary":  {"/api/v1/analytics/summary", get, classQuery, routeTimeout, a.summary},
		"/api/v1/analytics/trends":   {"/api/v1/analytics/trends", get, classQuery, routeTimeout, a.trends},
	}
	a.detail = &route{"/api/v1/earthquakes/{event_id}", get, classCheap, routeTimeout, a.detailH}
	a.device = &route{"/api/v1/me/devices/{installation_id}", []string{http.MethodPut, http.MethodDelete}, classNone, 0, a.devices}
	a.pushSubscription = &route{"/api/v1/push/subscriptions/{installation_id}", []string{http.MethodPut, http.MethodDelete}, classPush, routeTimeout, a.pushWrite}
	return a
}

const (
	detailPrefix = "/api/v1/earthquakes/"
	devicePrefix = "/api/v1/me/devices/"
	pushPrefix   = "/api/v1/push/subscriptions/"
)

// resolve maps an escaped path to a route; nil means unknown route.
func (a *API) resolve(p string) (*route, string) {
	if rt, ok := a.exact[p]; ok {
		return rt, ""
	}
	if rest, ok := strings.CutPrefix(p, detailPrefix); ok {
		if strings.Contains(rest, "/") {
			return nil, ""
		}
		return a.detail, rest
	}
	if rest, ok := strings.CutPrefix(p, devicePrefix); ok {
		if rest == "" || strings.Contains(rest, "/") {
			return nil, ""
		}
		return a.device, rest
	}
	if rest, ok := strings.CutPrefix(p, pushPrefix); ok {
		if rest == "" || strings.Contains(rest, "/") {
			return nil, ""
		}
		return a.pushSubscription, rest
	}
	return nil, ""
}

func (a *API) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	begin := time.Now()
	id := newRequestID()
	w := &statusWriter{ResponseWriter: rw}
	h := w.Header()
	h.Set("X-Request-ID", id)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")

	routeName := "unmatched"
	defer func() {
		if rec := recover(); rec != nil {
			// Never log the panic value itself: it may carry request data.
			a.log.Error("panic recovered", "route", routeName, "request_id", id, "panic_type", fmt.Sprintf("%T", rec))
			if rec == http.ErrAbortHandler {
				panic(rec)
			}
			if !w.wrote {
				writeAPIError(w, id, errInternal())
			}
		}
		status := w.status
		if status == 0 {
			status = http.StatusOK
		}
		a.log.Info("request",
			"method", r.Method,
			"route", routeName,
			"status", status,
			"error_code", w.code,
			"bytes", w.bytes,
			"duration_ms", time.Since(begin).Milliseconds(),
			"request_id", id)
	}()

	rt, param := a.resolve(r.URL.EscapedPath())
	if rt != nil {
		routeName = rt.name
	}

	if r.Method == http.MethodOptions && r.Header.Get("Origin") != "" &&
		r.Header.Get("Access-Control-Request-Method") != "" {
		a.preflight(w, r, id, rt)
		return
	}
	a.applyCORS(w, r)

	if rt == nil {
		writeAPIError(w, id, errNotFound())
		return
	}
	// HEAD is rejected uniformly: every route is GET-only (or PUT/DELETE).
	if !rt.allows(r.Method) {
		w.Header().Set("Allow", strings.Join(rt.methods, ", "))
		writeAPIError(w, id, apiError{status: http.StatusMethodNotAllowed, code: "method_not_allowed", message: "method not allowed"})
		return
	}

	if rt.class != classNone {
		lim := a.lim
		if rt.class == classPush {
			index := 0
			switch r.Method {
			case http.MethodPost:
				index = 1
			case http.MethodPut:
				index = 2
			case http.MethodDelete:
				index = 3
			}
			lim = a.pushLim[index]
		}
		if ok, retry := lim.allow(clientKey(r.RemoteAddr), a.now()); !ok {
			writeAPIError(w, id, apiError{status: http.StatusTooManyRequests, code: "rate_limited", message: "too many requests", retryAfter: retry})
			return
		}
	}
	if rt.class == classQuery || rt.class == classPush {
		sem := a.sem
		if rt.class == classPush {
			sem = a.pushSem
			if r.Method == http.MethodDelete {
				sem = a.revokeSem
			}
		}
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			writeAPIError(w, id, apiError{status: http.StatusTooManyRequests, code: "rate_limited", message: "server busy", retryAfter: 1})
			return
		}
	}

	ctx := r.Context()
	if rt.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, rt.timeout)
		defer cancel()
	}
	rt.h(&call{w: w, r: r, id: id, ctx: ctx, param: param, route: rt.name})
}

func (a *API) fail(c *call, e apiError) { writeAPIError(c.w, c.id, e) }

func (a *API) ok(c *call, data, meta any) {
	writeJSON(c.w, http.StatusOK, envelope{Data: data, Meta: meta})
}

func (a *API) regionsAvailable() bool { return a.reg != nil && len(a.reg.Entries) > 0 }

func (a *API) health(c *call) {
	writeJSON(c.w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *API) readiness(c *call) {
	if a.ready == nil || a.ready(c.ctx) != nil {
		writeJSON(c.w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
		return
	}
	writeJSON(c.w, http.StatusOK, map[string]string{"status": "ready"})
}

func (a *API) capabilities(c *call) {
	if e := noQuery(c.r); e != nil {
		a.fail(c, *e)
		return
	}
	a.ok(c, map[string]any{
		"region_filter":          a.regionsAvailable(),
		"location_notifications": false,
		"web_push":               a.pushAvailable(c.ctx),
		"risk_assessment":        a.eng != nil,
		"analytics_timezone":     "Asia/Jakarta",
	}, emptyMeta{})
}
