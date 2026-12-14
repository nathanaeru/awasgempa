package httpapi

import (
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"awasgempa/backend/internal/pushendpoint"
)

// PushStore reserves server-generated IDs and only writes reserved or active owned IDs.
// Delete must retain the ownership hash in a permanent tombstone.
type PushStore interface {
	ReservePush(context.Context, [32]byte) (string, error)
	PutPush(context.Context, string, [32]byte, PushSubscription) (bool, error)
	DeletePush(context.Context, string, [32]byte) (bool, error)
}
type pushCancelStore interface {
	CancelPush(context.Context, string, [32]byte) (bool, error)
}
type PushOptions struct {
	Enabled       bool
	CanEnroll     func(context.Context) bool
	Store         PushStore
	Ready         func(context.Context) error
	ManagedReady  func(context.Context) error
	PublicOrigin  string
	PublicKey     string
	EndpointHosts []string
}
type PushSubscription struct {
	Subscription struct {
		Endpoint string `json:"endpoint" bson:"endpoint"`
		Keys     struct {
			P256DH string `json:"p256dh" bson:"p256dh"`
			Auth   string `json:"auth" bson:"auth"`
		} `json:"keys" bson:"keys"`
		ExpirationTimeMS *int64 `json:"expiration_time_ms" bson:"expiration_time_ms"`
	} `json:"subscription" bson:"subscription"`
	Place struct {
		Lat          float64 `json:"lat" bson:"lat"`
		Lon          float64 `json:"lon" bson:"lon"`
		RadiusKM     float64 `json:"radius_km" bson:"radius_km"`
		MinMagnitude float64 `json:"min_magnitude" bson:"min_magnitude"`
	} `json:"place" bson:"place"`
	ConsentVersion string `json:"consent_version" bson:"consent_version"`
}

var pushID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-4[0-9a-fA-F]{3}-[89aAbB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)

func validPushHosts(hosts []string) bool {
	_, ok := pushendpoint.HostSet(hosts)
	return ok
}

func pushBytes(s string, n int) ([]byte, bool) {
	b, e := base64.RawURLEncoding.Strict().DecodeString(s)
	return b, e == nil && len(b) == n && base64.RawURLEncoding.EncodeToString(b) == s
}
func validPoint(s string) bool {
	b, ok := pushBytes(s, 65)
	if !ok || b[0] != 4 {
		return false
	}
	_, e := ecdh.P256().NewPublicKey(b)
	return e == nil
}
func (a *API) pushUnavailable(c *call) {
	a.fail(c, apiError{status: 503, code: "notifications_disabled", message: "notifications unavailable"})
}
func (a *API) pushAvailable(ctx context.Context) bool {
	p := a.push
	return p != nil && p.Enabled && p.Store != nil && p.Ready != nil &&
		validPushOrigin(p.PublicOrigin) && validPushHosts(p.EndpointHosts) && validPoint(p.PublicKey) && p.Ready(ctx) == nil &&
		(p.CanEnroll == nil || p.CanEnroll(ctx))
}
func (a *API) pushConfig(c *call) {
	if e := noQuery(c.r); e != nil {
		a.fail(c, *e)
		return
	}
	if !a.pushAvailable(c.ctx) {
		a.pushUnavailable(c)
		return
	}
	a.ok(c, map[string]string{"vapid_public_key": a.push.PublicKey}, emptyMeta{})
}
func validPushOrigin(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.Path == "" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && !strings.Contains(s, "#") && u.String() == s
}
func (a *API) pushReserve(c *call) {
	bad := func() { a.fail(c, apiError{status: 400, code: "bad_request", message: "invalid request"}) }
	if a.push == nil || a.push.Store == nil {
		a.pushUnavailable(c)
		return
	}
	if !validPushOrigin(a.push.PublicOrigin) || len(c.r.Header.Values("Origin")) != 1 || c.r.Header.Get("Origin") != a.push.PublicOrigin || c.r.URL.RawQuery != "" || c.r.URL.ForceQuery {
		bad()
		return
	}
	h := c.r.Header.Values("Authorization")
	if len(h) != 1 || !strings.HasPrefix(h[0], "Bearer ") {
		a.fail(c, apiError{status: 401, code: "unauthorized", message: "unauthorized"})
		return
	}
	token, ok := pushBytes(strings.TrimPrefix(h[0], "Bearer "), 32)
	if !ok {
		a.fail(c, apiError{status: 401, code: "unauthorized", message: "unauthorized"})
		return
	}
	if c.r.ContentLength != 0 || len(c.r.TransferEncoding) != 0 {
		bad()
		return
	}
	if !a.pushAvailable(c.ctx) {
		a.pushUnavailable(c)
		return
	}
	id, err := a.push.Store.ReservePush(c.ctx, sha256.Sum256(token))
	if err != nil || !pushID.MatchString(id) || id != strings.ToLower(id) {
		a.pushUnavailable(c)
		return
	}
	a.ok(c, map[string]string{"installation_id": id}, emptyMeta{})
}

func (a *API) pushWrite(c *call) {
	p := a.push
	put := c.r.Method == http.MethodPut
	if p == nil || p.Store == nil || (put && (p.Ready == nil || !p.Enabled)) || (!put && p.ManagedReady == nil) {
		a.pushUnavailable(c)
		return
	}
	bad := func() { a.fail(c, apiError{status: 400, code: "bad_request", message: "invalid request"}) }
	unauthorized := func() { a.fail(c, apiError{status: 401, code: "unauthorized", message: "unauthorized"}) }
	if !validPushOrigin(p.PublicOrigin) || len(c.r.Header.Values("Origin")) != 1 || c.r.Header.Get("Origin") != p.PublicOrigin || !pushID.MatchString(c.param) || c.r.URL.RawQuery != "" {
		bad()
		return
	}
	h := c.r.Header.Values("Authorization")
	if len(h) != 1 || !strings.HasPrefix(h[0], "Bearer ") {
		unauthorized()
		return
	}
	token, ok := pushBytes(strings.TrimPrefix(h[0], "Bearer "), 32)
	if !ok {
		unauthorized()
		return
	}
	hash := sha256.Sum256(token)
	id := strings.ToLower(c.param)
	if !put {
		cancel := c.r.Header.Values("X-AWG-Cancel-Unconfirmed")
		if len(cancel) > 1 || (len(cancel) == 1 && cancel[0] != "1") {
			bad()
			return
		}
		if p.ManagedReady(c.ctx) != nil {
			a.pushUnavailable(c)
			return
		}
		var owned bool
		var e error
		if len(cancel) == 1 {
			if store, ok := p.Store.(pushCancelStore); ok {
				owned, e = store.CancelPush(c.ctx, id, hash)
			} else {
				a.pushUnavailable(c)
				return
			}
		} else {
			owned, e = p.Store.DeletePush(c.ctx, id, hash)
		}
		if e != nil {
			a.pushUnavailable(c)
		} else if !owned {
			unauthorized()
		} else {
			c.w.WriteHeader(204)
		}
		return
	}
	if !validPushHosts(p.EndpointHosts) || !validPoint(p.PublicKey) {
		a.pushUnavailable(c)
		return
	}
	if c.r.ContentLength <= 0 || c.r.ContentLength > 8192 || len(c.r.TransferEncoding) != 0 {
		bad()
		return
	}
	deadline := time.Now().Add(routeTimeout)
	if d, ok := c.ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	// Fail closed if the writer cannot enforce a deadline; context cancellation
	// alone does not interrupt reads from a server request body.
	if http.NewResponseController(c.w).SetReadDeadline(deadline) != nil {
		a.pushUnavailable(c)
		return
	}
	raw, e := io.ReadAll(io.LimitReader(c.r.Body, 8193))
	if e != nil || len(raw) > 8192 || int64(len(raw)) != c.r.ContentLength {
		bad()
		return
	}
	if !validPushShape(raw) {
		bad()
		return
	}
	var req PushSubscription
	if json.Unmarshal(raw, &req) != nil || !a.validPush(p, req) {
		bad()
		return
	}
	if !a.pushAvailable(c.ctx) {
		a.pushUnavailable(c)
		return
	}
	owned, e := p.Store.PutPush(c.ctx, id, hash, req)
	if e != nil {
		a.pushUnavailable(c)
	} else if !owned {
		unauthorized()
	} else {
		c.w.WriteHeader(204)
	}
}
func (a *API) validPush(p *PushOptions, r PushSubscription) bool {
	s := r.Subscription
	place := r.Place
	hosts, ok := pushendpoint.HostSet(p.EndpointHosts)
	if !ok || !pushendpoint.Valid(s.Endpoint, hosts) {
		return false
	}
	if !validPoint(s.Keys.P256DH) {
		return false
	}
	if _, ok := pushBytes(s.Keys.Auth, 16); !ok {
		return false
	}
	if s.ExpirationTimeMS != nil && *s.ExpirationTimeMS <= a.now().UnixMilli() {
		return false
	}
	return place.Lat >= -90 && place.Lat <= 90 && place.Lon >= -180 && place.Lon <= 180 && place.RadiusKM >= 25 && place.RadiusKM <= 500 && place.MinMagnitude >= 5 && place.MinMagnitude <= 8 && r.ConsentVersion == "v1"
}

func validPushShape(raw []byte) bool {
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	var walk func(map[string]any) error
	walk = func(schema map[string]any) error {
		t, e := d.Token()
		if e != nil || t != json.Delim('{') {
			return errors.New("object")
		}
		seen := map[string]bool{}
		for d.More() {
			k, e := d.Token()
			if e != nil {
				return e
			}
			key, ok := k.(string)
			if !ok || seen[key] {
				return errors.New("key")
			}
			child, ok := schema[key]
			if !ok {
				return errors.New("unknown")
			}
			seen[key] = true
			if nested, ok := child.(map[string]any); ok {
				if e = walk(nested); e != nil {
					return e
				}
			} else {
				var v json.RawMessage
				if e = d.Decode(&v); e != nil {
					return e
				}
				if string(v) == "null" && key != "expiration_time_ms" {
					return errors.New("null")
				}
			}
		}
		if _, e = d.Token(); e != nil {
			return e
		}
		if len(seen) != len(schema) {
			return errors.New("missing")
		}
		return nil
	}
	schema := map[string]any{"subscription": map[string]any{"endpoint": nil, "keys": map[string]any{"p256dh": nil, "auth": nil}, "expiration_time_ms": nil}, "place": map[string]any{"lat": nil, "lon": nil, "radius_km": nil, "min_magnitude": nil}, "consent_version": nil}
	if walk(schema) != nil {
		return false
	}
	_, e := d.Token()
	return e == io.EOF
}
