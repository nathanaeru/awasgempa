package push

import (
	"context"
	"crypto/ecdh"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"awasgempa/backend/internal/pushendpoint"
	webpush "github.com/SherClockHolmes/webpush-go"
)

const (
	connectTimeout  = 5 * time.Second
	tlsTimeout      = 5 * time.Second
	headerTimeout   = 5 * time.Second
	clientTimeout   = 10 * time.Second
	maxEndpointLen  = pushendpoint.MaxEndpointLen
	maxPayloadLen   = 4000
	maxKeyFileLen   = 256
	maxDialAnswers  = 16
	maxDialAttempts = 4
	maxRetryHeader  = 64
	maxRetryAfter   = 24 * time.Hour
	// LargeRetryAfter is returned for any Retry-After beyond maxRetryAfter. It is far
	// above the 30 minute event window so the worker will not retry.
	LargeRetryAfter = 24 * time.Hour
)

// Errors are deliberately generic; they never contain endpoints, bodies or keys.
var (
	ErrWebPushConfig    = errors.New("web push configuration invalid")
	ErrWebPushEndpoint  = errors.New("web push endpoint rejected")
	ErrWebPushRequest   = errors.New("web push request invalid")
	ErrWebPushTransport = errors.New("web push delivery outcome unknown")
	errBlockedDial      = errors.New("web push connection blocked")
)

type httpDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// WebPush implements Transport over webpush-go with a hardened HTTP client.
type WebPush struct {
	public, private, contact string
	hosts                    map[string]struct{}
	client                   httpDoer
	now                      func() time.Time
}

var _ Transport = (*WebPush)(nil)

// NewWebPush validates all configuration and builds the only HTTP client used.
// privateKeyFile holds the base64url raw 32-byte VAPID private scalar.
func NewWebPush(publicKey, privateKeyFile, contact string, endpointHosts []string) (*WebPush, error) {
	hosts, err := hostSet(endpointHosts)
	if err != nil {
		return nil, err
	}
	d := &guardedDialer{hosts: hosts, timeout: connectTimeout, lookup: lookupPublic, dial: dialTCP}
	tr := &http.Transport{
		Proxy:                  nil,
		DialContext:            d.DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    tlsTimeout,
		ResponseHeaderTimeout:  headerTimeout,
		MaxResponseHeaderBytes: 16 << 10,
		DisableKeepAlives:      true,
		MaxIdleConns:           0,
		ForceAttemptHTTP2:      false,
	}
	client := &http.Client{
		Transport:     tr,
		Timeout:       clientTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return newWebPush(publicKey, privateKeyFile, contact, hosts, client)
}

func newWebPush(publicKey, privateKeyFile, contact string, hosts map[string]struct{}, c httpDoer) (*WebPush, error) {
	if c == nil || len(hosts) == 0 {
		return nil, ErrWebPushConfig
	}
	priv, err := readKeyFile(privateKeyFile)
	if err != nil {
		return nil, err
	}
	pubBytes, err := decodeB64(publicKey)
	if err != nil || len(pubBytes) != 65 {
		return nil, ErrWebPushConfig
	}
	if string(priv.PublicKey().Bytes()) != string(pubBytes) {
		return nil, ErrWebPushConfig
	}
	ct, err := validateContact(contact)
	if err != nil {
		return nil, err
	}
	return &WebPush{
		public:  base64.RawURLEncoding.EncodeToString(pubBytes),
		private: base64.RawURLEncoding.EncodeToString(priv.Bytes()),
		contact: ct,
		hosts:   hosts,
		client:  c,
		now:     time.Now,
	}, nil
}

func decodeB64(s string) ([]byte, error) {
	if s == "" || len(s) > 256 {
		return nil, ErrWebPushConfig
	}
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

func readKeyFile(path string) (*ecdh.PrivateKey, error) {
	if path == "" || !filepath.IsAbs(path) {
		return nil, ErrWebPushConfig
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, ErrWebPushConfig
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&^0o600 != 0 || st.Size() < 1 || st.Size() > maxKeyFileLen {
		return nil, ErrWebPushConfig
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); !ok || int(sys.Uid) != os.Geteuid() {
		return nil, ErrWebPushConfig
	}
	data, err := io.ReadAll(io.LimitReader(f, maxKeyFileLen+1))
	if err != nil || len(data) > maxKeyFileLen {
		return nil, ErrWebPushConfig
	}
	raw, err := decodeB64(strings.TrimSpace(string(data)))
	if err != nil || len(raw) != 32 {
		return nil, ErrWebPushConfig
	}
	k, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		return nil, ErrWebPushConfig
	}
	return k, nil
}

func validDNSName(h string) bool {
	return pushendpoint.ValidDNSName(h)
}

func hostSet(hosts []string) (map[string]struct{}, error) {
	m, ok := pushendpoint.HostSet(hosts)
	if !ok {
		return nil, ErrWebPushConfig
	}
	return m, nil
}

func asciiClean(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

func validateContact(s string) (string, error) {
	if len(s) < 6 || len(s) > 254 || !asciiClean(s) || strings.HasPrefix(strings.ToLower(s), "mailto:") {
		return "", ErrWebPushConfig
	}
	if strings.HasPrefix(s, "https://") {
		u, err := url.Parse(s)
		if err != nil || len(s) > 200 || u.User != nil || u.Fragment != "" || strings.Contains(s, "#") || u.RawQuery != "" || strings.Contains(s, "?") || u.Opaque != "" || u.Port() != "" || !validDNSName(u.Hostname()) || u.Host != u.Hostname() {
			return "", ErrWebPushConfig
		}
		return s, nil
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Name != "" || a.Address != s || strings.Count(s, "@") != 1 {
		return "", ErrWebPushConfig
	}
	at := strings.IndexByte(s, '@')
	local, domain := s[:at], s[at+1:]
	if local == "" || len(local) > 64 || strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") || strings.Contains(local, "..") {
		return "", ErrWebPushConfig
	}
	for _, c := range []byte(local) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(".!#$%&'*+/=?^_`{|}~-", c) >= 0) {
			return "", ErrWebPushConfig
		}
	}
	if !validDNSName(strings.ToLower(domain)) {
		return "", ErrWebPushConfig
	}
	return s, nil
}

func (w *WebPush) validateEndpoint(raw string) error {
	if !pushendpoint.Valid(raw, w.hosts) {
		return ErrWebPushEndpoint
	}
	return nil
}

func validateKeys(p256dh, auth string) (string, string, error) {
	p, err := decodeB64(p256dh)
	if err != nil || len(p) != 65 || p[0] != 4 {
		return "", "", ErrWebPushRequest
	}
	if _, err := ecdh.P256().NewPublicKey(p); err != nil {
		return "", "", ErrWebPushRequest
	}
	a, err := decodeB64(auth)
	if err != nil || len(a) != 16 {
		return "", "", ErrWebPushRequest
	}
	return base64.RawURLEncoding.EncodeToString(p), base64.RawURLEncoding.EncodeToString(a), nil
}

// Send returns a status only when an HTTP response was received. Any other outcome
// is an error, which the worker records as unknown.
func (w *WebPush) Send(ctx context.Context, in Installation, payload []byte, ttlSeconds int) (int, time.Duration, error) {
	if w == nil || w.client == nil || ctx == nil {
		return 0, 0, ErrWebPushConfig
	}
	if ctx.Err() != nil {
		return 0, 0, ErrWebPushTransport
	}
	if len(payload) == 0 || len(payload) > maxPayloadLen || ttlSeconds < 1 || ttlSeconds > int(MaxTTL/time.Second) {
		return 0, 0, ErrWebPushRequest
	}
	if err := w.validateEndpoint(in.Endpoint); err != nil {
		return 0, 0, err
	}
	p, a, err := validateKeys(in.P256DH, in.Auth)
	if err != nil {
		return 0, 0, err
	}
	resp, err := webpush.SendNotificationWithContext(ctx, payload, &webpush.Subscription{
		Endpoint: in.Endpoint,
		Keys:     webpush.Keys{Auth: a, P256dh: p},
	}, &webpush.Options{
		HTTPClient:      w.client,
		Subscriber:      w.contact,
		VAPIDPublicKey:  w.public,
		VAPIDPrivateKey: w.private,
		TTL:             ttlSeconds,
		Urgency:         webpush.UrgencyHigh,
	})
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if err != nil || resp == nil || resp.StatusCode < 200 || resp.StatusCode > 599 {
		return 0, 0, ErrWebPushTransport
	}
	var after time.Duration
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		after = parseRetryAfter(resp.Header.Values("Retry-After"), w.now())
	}
	return resp.StatusCode, after, nil
}

// parseRetryAfter honors only well-formed values; the largest valid value wins so a
// retry is never made earlier than any server instruction. Larger than 24h maps to
// LargeRetryAfter.
func parseRetryAfter(values []string, now time.Time) time.Duration {
	var best time.Duration
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || len(v) > maxRetryHeader {
			continue
		}
		var d time.Duration
		if v[0] >= '0' && v[0] <= '9' {
			if len(v) > 10 {
				d = LargeRetryAfter
			} else {
				var n int64
				ok := true
				for _, c := range []byte(v) {
					if c < '0' || c > '9' {
						ok = false
						break
					}
					n = n*10 + int64(c-'0')
				}
				if !ok {
					continue
				}
				if n > int64(maxRetryAfter/time.Second) {
					d = LargeRetryAfter
				} else {
					d = time.Duration(n) * time.Second
				}
			}
		} else {
			t, err := http.ParseTime(v)
			if err != nil {
				continue
			}
			d = t.Sub(now)
			if d < 0 {
				d = 0
			}
			if d > maxRetryAfter {
				d = LargeRetryAfter
			}
		}
		if d > best {
			best = d
		}
	}
	return best
}

type guardedDialer struct {
	hosts   map[string]struct{}
	timeout time.Duration
	lookup  func(ctx context.Context, host string) ([]netip.Addr, error)
	dial    func(ctx context.Context, network, addr string) (net.Conn, error)
}

func lookupPublic(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func dialTCP(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: connectTimeout}
	return d.DialContext(ctx, network, addr)
}

// DialContext resolves inside the dial, rejects the whole answer set if any address
// is nonpublic, and connects only to a vetted IP on port 443. TLS verification still
// uses the request's original hostname because net/http performs it.
func (d *guardedDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" {
		return nil, errBlockedDial
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port != "443" {
		return nil, errBlockedDial
	}
	if _, ok := d.hosts[host]; !ok {
		return nil, errBlockedDial
	}
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	answers, err := d.lookup(ctx, host)
	if err != nil || len(answers) == 0 || len(answers) > maxDialAnswers {
		return nil, errBlockedDial
	}
	vetted := make([]netip.Addr, 0, len(answers))
	for _, a := range answers {
		if a.Zone() != "" {
			return nil, errBlockedDial
		}
		a = a.Unmap()
		if !publicIP(a) {
			return nil, errBlockedDial
		}
		vetted = append(vetted, a)
	}
	if len(vetted) > maxDialAttempts {
		vetted = vetted[:maxDialAttempts]
	}
	for _, a := range vetted {
		if ctx.Err() != nil {
			break
		}
		c, err := d.dial(ctx, "tcp", netip.AddrPortFrom(a, 443).String())
		if err == nil {
			return c, nil
		}
	}
	return nil, errBlockedDial
}

var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		// IPv4 special-use
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16",
		"192.31.196.0/24", "192.52.193.0/24", "192.175.48.0/24",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		// IPv6 special-use inside or near global unicast
		"64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32",
		"2002::/16", "2620:4f:8000::/48", "3fff::/20", "5f00::/16", "fc00::/7", "fe80::/10", "ff00::/8",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

var globalV6 = netip.MustParsePrefix("2000::/3")

func publicIP(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" || a.Is4In6() {
		return false
	}
	if a.IsUnspecified() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() || a.IsInterfaceLocalMulticast() {
		return false
	}
	if a.Is6() && !globalV6.Contains(a) {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return false
		}
	}
	return true
}
