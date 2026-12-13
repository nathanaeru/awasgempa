package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testEndpoint = "https://push.example.test/send/abc"

func mac(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}

// decryptAES128GCM is a test-only RFC 8291 receiver used to verify the library output.
func decryptAES128GCM(t *testing.T, body []byte, ua *ecdh.PrivateKey, auth []byte) []byte {
	t.Helper()
	if len(body) < 21 {
		t.Fatal("short body")
	}
	salt := body[:16]
	idlen := int(body[20])
	if len(body) < 21+idlen || idlen != 65 {
		t.Fatal("bad header")
	}
	asPubB := body[21 : 21+idlen]
	ct := body[21+idlen:]
	if int(binary.BigEndian.Uint32(body[16:20])) < len(ct) {
		t.Fatal("record size too small")
	}
	asPub, err := ecdh.P256().NewPublicKey(asPubB)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := ua.ECDH(asPub)
	if err != nil {
		t.Fatal(err)
	}
	prkKey := mac(auth, secret)
	keyInfo := append([]byte("WebPush: info\x00"), ua.PublicKey().Bytes()...)
	keyInfo = append(keyInfo, asPubB...)
	ikm := mac(prkKey, append(keyInfo, 1))
	prk := mac(salt, ikm)
	cek := mac(prk, append([]byte("Content-Encoding: aes128gcm\x00"), 1))[:16]
	nonce := mac(prk, append([]byte("Content-Encoding: nonce\x00"), 1))[:12]
	blk, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(blk)
	pt, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		t.Fatal("decrypt failed")
	}
	i := len(pt) - 1
	for i >= 0 && pt[i] == 0 {
		i--
	}
	if i < 0 || pt[i] != 2 {
		t.Fatal("bad padding")
	}
	return pt[:i]
}

type closeTracker struct {
	io.Reader
	closed *bool
}

func (c closeTracker) Close() error { *c.closed = true; return nil }

type fakeClient struct {
	t        *testing.T
	ua       *ecdh.PrivateKey
	auth     []byte
	want     []byte
	status   int
	header   http.Header
	err      error
	calls    int
	closed   bool
	vapidPub string
}

func (f *fakeClient) Do(r *http.Request) (*http.Response, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if r.Method != http.MethodPost || r.URL.String() != testEndpoint {
		f.t.Fatalf("unexpected request %s", r.Method)
	}
	if r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("TTL") != "120" {
		f.t.Fatal("bad headers")
	}
	if a := r.Header.Get("Authorization"); !strings.HasPrefix(a, "vapid t=") || !strings.Contains(a, "k="+f.vapidPub) {
		f.t.Fatal("bad vapid header")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8192))
	if err != nil {
		f.t.Fatal(err)
	}
	if got := decryptAES128GCM(f.t, body, f.ua, f.auth); !bytes.Equal(got, f.want) {
		f.t.Fatal("payload mismatch")
	}
	h := f.header
	if h == nil {
		h = http.Header{}
	}
	return &http.Response{StatusCode: f.status, Header: h, Body: closeTracker{strings.NewReader("secret-body"), &f.closed}}, nil
}

type webPushFixture struct {
	wp      *WebPush
	fc      *fakeClient
	in      Installation
	payload []byte
	pubB64  string
	keyPath string
}

func writeKey(t *testing.T, priv *ecdh.PrivateKey, mode os.FileMode) string {
	p := filepath.Join(t.TempDir(), "vapid.key")
	if err := os.WriteFile(p, []byte(base64.RawURLEncoding.EncodeToString(priv.Bytes())+"\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func newFixture(t *testing.T) webPushFixture {
	t.Helper()
	vapid, _ := ecdh.P256().GenerateKey(rand.Reader)
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	rand.Read(auth)
	pub := base64.RawURLEncoding.EncodeToString(vapid.PublicKey().Bytes())
	payload := []byte(`{"title":"Info gempa"}`)
	fc := &fakeClient{t: t, ua: ua, auth: auth, want: payload, status: 201, vapidPub: pub}
	hosts, _ := hostSet([]string{"push.example.test"})
	path := writeKey(t, vapid, 0o600)
	wp, err := newWebPush(pub, path, "ops@example.com", hosts, fc)
	if err != nil {
		t.Fatal(err)
	}
	return webPushFixture{wp, fc, Installation{
		Endpoint: testEndpoint,
		P256DH:   base64.RawURLEncoding.EncodeToString(ua.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(auth),
	}, payload, pub, path}
}

func TestSendEncryptsAndClassifies(t *testing.T) {
	f := newFixture(t)
	st, after, err := f.wp.Send(context.Background(), f.in, f.payload, 120)
	if err != nil || st != 201 || after != 0 || !f.fc.closed {
		t.Fatalf("got %d %v %v closed=%v", st, after, err, f.fc.closed)
	}
	f.fc.status = 429
	f.fc.header = http.Header{"Retry-After": {"90"}}
	st, after, err = f.wp.Send(context.Background(), f.in, f.payload, 120)
	if err != nil || st != 429 || after != 90*time.Second {
		t.Fatalf("got %d %v %v", st, after, err)
	}
	f.fc.status = 302
	if st, _, err = f.wp.Send(context.Background(), f.in, f.payload, 120); err != nil || st != 302 {
		t.Fatal("3xx must be returned as status, never followed")
	}
}

func TestSendErrorsAreGenericAndUnknown(t *testing.T) {
	f := newFixture(t)
	f.fc.err = errors.New(testEndpoint + " secret-token")
	st, _, err := f.wp.Send(context.Background(), f.in, f.payload, 120)
	if st != 0 || err == nil || strings.Contains(err.Error(), "example") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("bad error %v", err)
	}
	f.fc.err = nil
	f.fc.status = 99
	if st, _, err = f.wp.Send(context.Background(), f.in, f.payload, 120); err == nil || st != 0 {
		t.Fatal("unclassified status must be unknown")
	}
	f.fc.status = 201
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := f.fc.calls
	if _, _, err = f.wp.Send(ctx, f.in, f.payload, 120); err == nil || f.fc.calls != calls {
		t.Fatal("canceled ctx must not send")
	}
}

func TestSendRejectsBadInput(t *testing.T) {
	f := newFixture(t)
	bad := f.in
	bad.Auth = base64.RawURLEncoding.EncodeToString(make([]byte, 15))
	other, _ := ecdh.P256().GenerateKey(rand.Reader)
	bad2 := f.in
	bad2.P256DH = base64.RawURLEncoding.EncodeToString(other.PublicKey().Bytes()[:64])
	bad3 := f.in
	pt := other.PublicKey().Bytes()
	pt[64] ^= 1 // off-curve
	bad3.P256DH = base64.RawURLEncoding.EncodeToString(pt)
	for i, in := range []Installation{bad, bad2, bad3} {
		if _, _, err := f.wp.Send(context.Background(), in, f.payload, 120); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
	for _, ttl := range []int{0, -1, 601} {
		if _, _, err := f.wp.Send(context.Background(), f.in, f.payload, ttl); err == nil {
			t.Fatal("ttl accepted")
		}
	}
	if _, _, err := f.wp.Send(context.Background(), f.in, nil, 120); err == nil {
		t.Fatal("empty payload accepted")
	}
	if f.fc.calls != 0 {
		t.Fatal("client contacted for invalid input")
	}
}

func TestEndpointValidation(t *testing.T) {
	f := newFixture(t)
	ok := []string{testEndpoint, "https://push.example.test:443/a", "https://push.example.test/a?b=c"}
	bad := []string{
		"", "http://push.example.test/a", "https://push.example.test", "https://push.example.test/",
		"https://push.example.test//", "https://Push.example.test/a", "https://PUSH.EXAMPLE.TEST/a",
		"https://push.example.test:8443/a", "https://push.example.test./a", "https://u:p@push.example.test/a",
		"https://push.example.test/a#f", "https://push.example.test/a#", "https://other.example.test/a",
		"https://127.0.0.1/a", "https://[::1]/a", "https://push.example.test/../a", "https://push.example.test/a b",
		"https://push.example.test\\@evil.test/a", "https://push.example.test@evil.test/a",
		"https://sub.push.example.test/a", "HTTPS://push.example.test/a", " https://push.example.test/a",
		"https://push.example.test/" + strings.Repeat("a", maxEndpointLen),
		"https://push.example.test/%2e%2e/a", "https://push.example.test:/a",
	}
	for _, s := range ok {
		if err := f.wp.validateEndpoint(s); err != nil {
			t.Errorf("rejected %q", s)
		}
	}
	for _, s := range bad {
		if err := f.wp.validateEndpoint(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestContactValidationPreserved(t *testing.T) {
	for _, tc := range []struct {
		contact string
		valid   bool
	}{
		{"ops@EXAMPLE.com", true}, {"https://example.com/contact", true},
		{"https://a.b/contact", false}, {"ops@host.123", false},
		{"https://example.com:443/contact", false}, {"https://example.com/contact?", false},
	} {
		got, err := validateContact(tc.contact)
		if (err == nil) != tc.valid || (tc.valid && got != tc.contact) {
			t.Errorf("contact %q: got %q, %v", tc.contact, got, err)
		}
	}
}

func TestConfigValidation(t *testing.T) {
	vapid, _ := ecdh.P256().GenerateKey(rand.Reader)
	other, _ := ecdh.P256().GenerateKey(rand.Reader)
	pub := base64.RawURLEncoding.EncodeToString(vapid.PublicKey().Bytes())
	hosts := []string{"push.example.test"}
	good := writeKey(t, vapid, 0o600)
	if _, err := NewWebPush(pub, good, "ops@example.com", hosts); err != nil {
		t.Fatalf("good config rejected: %v", err)
	}
	if _, err := NewWebPush(pub, good, "https://example.com/contact", hosts); err != nil {
		t.Fatal("https contact rejected")
	}
	if _, err := NewWebPush(pub, writeKey(t, vapid, 0o644), "ops@example.com", hosts); err == nil {
		t.Fatal("group/world readable key accepted")
	}
	if _, err := NewWebPush(pub, writeKey(t, vapid, 0o700), "ops@example.com", hosts); err == nil {
		t.Fatal("executable key accepted")
	}
	if _, err := NewWebPush(base64.RawURLEncoding.EncodeToString(other.PublicKey().Bytes()), good, "ops@example.com", hosts); err == nil {
		t.Fatal("mismatched public key accepted")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(good, link); err == nil {
		if _, err := NewWebPush(pub, link, "ops@example.com", hosts); err == nil {
			t.Fatal("symlink key accepted")
		}
	}
	big := filepath.Join(t.TempDir(), "big")
	os.WriteFile(big, bytes.Repeat([]byte("a"), 1000), 0o600)
	if _, err := NewWebPush(pub, big, "ops@example.com", hosts); err == nil {
		t.Fatal("oversized key accepted")
	}
	if _, err := NewWebPush(pub, t.TempDir(), "ops@example.com", hosts); err == nil {
		t.Fatal("directory accepted")
	}
	if _, err := NewWebPush(pub, "relative", "ops@example.com", hosts); err == nil {
		t.Fatal("relative path accepted")
	}
	for _, c := range []string{"", "mailto:ops@example.com", "Ops <ops@example.com>", "ops@localhost", "ops@example.com\r\nX: y", "a@b@example.com", "http://example.com/x", "https://u@example.com/x", "https://example.com/x#f", "https://127.0.0.1/x", "ops@1.2.3.4", "ops@[1.2.3.4]"} {
		if _, err := NewWebPush(pub, good, c, hosts); err == nil {
			t.Errorf("contact %q accepted", c)
		}
	}
	for _, h := range [][]string{nil, {}, {"Push.example.test"}, {"127.0.0.1"}, {"push.example.test."}, {"*.example.test"}, {"push.example.test:443"}, {"localhost"}, {"::1"}} {
		if _, err := NewWebPush(pub, good, "ops@example.com", h); err == nil {
			t.Errorf("hosts %v accepted", h)
		}
	}
}

func TestClientHardening(t *testing.T) {
	vapid, _ := ecdh.P256().GenerateKey(rand.Reader)
	pub := base64.RawURLEncoding.EncodeToString(vapid.PublicKey().Bytes())
	wp, err := NewWebPush(pub, writeKey(t, vapid, 0o400), "ops@example.com", []string{"push.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	c := wp.client.(*http.Client)
	tr := c.Transport.(*http.Transport)
	if tr.Proxy != nil || tr.DialContext == nil || tr.TLSHandshakeTimeout <= 0 || tr.ResponseHeaderTimeout <= 0 || c.Timeout <= 0 || tr.TLSClientConfig.InsecureSkipVerify || tr.TLSClientConfig.MinVersion < 0x0303 {
		t.Fatal("client not hardened")
	}
	if err := c.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatal("redirects not disabled")
	}
}

func TestPublicIP(t *testing.T) {
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "2a00:1450:4001::1"} {
		if !publicIP(netip.MustParseAddr(s)) {
			t.Errorf("%s should be public", s)
		}
	}
	for _, s := range []string{
		"0.0.0.0", "0.1.2.3", "10.1.1.1", "100.64.0.1", "127.0.0.1", "169.254.169.254", "172.16.0.1", "192.0.0.1",
		"192.0.2.1", "192.168.1.1", "198.18.0.1", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"192.31.196.1", "192.52.193.1", "192.175.48.1", "2620:4f:8000::1",
		"::", "::1", "::ffff:127.0.0.1", "::ffff:8.8.8.8", "::127.0.0.1", "fe80::1", "fc00::1", "fd00::1", "ff02::1",
		"2001:db8::1", "2001::1", "2002:7f00:1::1", "64:ff9b::7f00:1", "100::1", "3fff::1",
	} {
		if publicIP(netip.MustParseAddr(s)) {
			t.Errorf("%s should be rejected", s)
		}
	}
}

func dialer(answers []netip.Addr, lerr error, dialed *[]string) *guardedDialer {
	hosts, _ := hostSet([]string{"push.example.test"})
	return &guardedDialer{
		hosts: hosts, timeout: time.Second,
		lookup: func(context.Context, string) ([]netip.Addr, error) { return answers, lerr },
		dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			*dialed = append(*dialed, addr)
			c, _ := net.Pipe()
			return c, nil
		},
	}
}

func TestGuardedDialer(t *testing.T) {
	pubA, pubB := netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("2606:4700:4700::1111")
	var dialed []string
	c, err := dialer([]netip.Addr{pubA, pubB}, nil, &dialed).DialContext(context.Background(), "tcp", "push.example.test:443")
	if err != nil || len(dialed) != 1 || dialed[0] != "8.8.8.8:443" {
		t.Fatalf("got %v %v", dialed, err)
	}
	c.Close()
	cases := []struct {
		name, network, addr string
		answers             []netip.Addr
		lerr                error
	}{
		{"mixed", "tcp", "push.example.test:443", []netip.Addr{pubA, netip.MustParseAddr("127.0.0.1")}, nil},
		{"mixed v6", "tcp", "push.example.test:443", []netip.Addr{pubB, netip.MustParseAddr("fe80::1")}, nil},
		{"mapped loopback", "tcp", "push.example.test:443", []netip.Addr{netip.MustParseAddr("::ffff:127.0.0.1")}, nil},
		{"zone", "tcp", "push.example.test:443", []netip.Addr{netip.MustParseAddr("fe80::1%eth0")}, nil},
		{"empty", "tcp", "push.example.test:443", nil, nil},
		{"lookup error", "tcp", "push.example.test:443", nil, errors.New("x")},
		{"port", "tcp", "push.example.test:80", []netip.Addr{pubA}, nil},
		{"host", "tcp", "other.example.test:443", []netip.Addr{pubA}, nil},
		{"ip literal", "tcp", "8.8.8.8:443", []netip.Addr{pubA}, nil},
		{"network", "udp", "push.example.test:443", []netip.Addr{pubA}, nil},
	}
	for _, tc := range cases {
		dialed = nil
		if c, err := dialer(tc.answers, tc.lerr, &dialed).DialContext(context.Background(), tc.network, tc.addr); err == nil || len(dialed) != 0 {
			if c != nil {
				c.Close()
			}
			t.Errorf("%s: not blocked", tc.name)
		}
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		in   []string
		want time.Duration
	}{
		{nil, 0}, {[]string{"0"}, 0}, {[]string{"120"}, 120 * time.Second}, {[]string{" 5 "}, 5 * time.Second},
		{[]string{"86400"}, 24 * time.Hour}, {[]string{"86401"}, LargeRetryAfter}, {[]string{"99999999999999"}, LargeRetryAfter},
		{[]string{"-5"}, 0}, {[]string{"1.5"}, 0}, {[]string{"abc"}, 0}, {[]string{strings.Repeat("1", 100)}, 0},
		{[]string{now.Add(time.Hour).Format(http.TimeFormat)}, time.Hour},
		{[]string{now.Add(-time.Hour).Format(http.TimeFormat)}, 0},
		{[]string{now.Add(100 * time.Hour).Format(http.TimeFormat)}, LargeRetryAfter},
		{[]string{"10", "300", "bad"}, 300 * time.Second},
	}
	for _, tc := range cases {
		if got := parseRetryAfter(tc.in, now); got != tc.want {
			t.Errorf("%v: got %v want %v", tc.in, got, tc.want)
		}
	}
	if LargeRetryAfter <= 10*Window {
		t.Fatal("sentinel must be well above event window")
	}
}
