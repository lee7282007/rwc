package relaycert_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/relaycert"
)

// now is the fake clock every check in these tests reads. It is years from
// the real date on purpose: every certificate here is valid only around it,
// so a handshake that judged them by the real clock (tls.Config.Time not
// set) would refuse them all, and the tests would say so.
var now = time.Date(2031, 3, 14, 12, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

// testCA issues the certificates the relay under test presents; checks trust
// it and nothing else.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pool *x509.CertPool
	// chain is what a relay sends after the leaf: the intermediates between
	// the leaf and the root in pool.
	chain [][]byte
}

var serial atomic.Int64

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newCA(t *testing.T) *testCA {
	t.Helper()
	key := newKey(t)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(serial.Add(1)),
		Subject:               pkix.Name{CommonName: "Test Relay CA"},
		NotBefore:             now.Add(-365 * day),
		NotAfter:              now.Add(3650 * day),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &testCA{cert: cert, key: key, pool: pool}
}

// leaf issues a server certificate for host, valid from notBefore to notAfter.
func (ca *testCA) leaf(t *testing.T, host string, notBefore, notAfter time.Time) tls.Certificate {
	t.Helper()
	key := newKey(t)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial.Add(1)),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: append([][]byte{der}, ca.chain...), PrivateKey: key}
}

// intermediate is a CA under ca, valid from notBefore to notAfter, that
// issues leaves the relay sends with it; checks still trust only ca's root.
func (ca *testCA) intermediate(t *testing.T, notBefore, notAfter time.Time) *testCA {
	t.Helper()
	key := newKey(t)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(serial.Add(1)),
		Subject:               pkix.Name{CommonName: "Test Relay Intermediate"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCA{cert: cert, key: key, pool: ca.pool, chain: append([][]byte{der}, ca.chain...)}
}

// withCriticalExtension is a leaf for host carrying a critical extension
// no verifier knows, which a phone refuses like any untrusted certificate.
func (ca *testCA) withCriticalExtension(t *testing.T, host string) tls.Certificate {
	t.Helper()
	key := newKey(t)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial.Add(1)),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    now.Add(-day),
		NotAfter:     now.Add(60 * day),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		ExtraExtensions: []pkix.Extension{
			{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 55555, 1}, Critical: true, Value: []byte{0x05, 0x00}},
		},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// selfSigned is a certificate for host that no CA vouches for.
func selfSigned(t *testing.T, host string) tls.Certificate {
	t.Helper()
	key := newKey(t)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial.Add(1)),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    now.Add(-day),
		NotAfter:     now.Add(90 * day),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// relay is a TLS server whose certificate a test can swap between checks.
type relay struct {
	srv        *httptest.Server
	cert       atomic.Pointer[tls.Certificate]
	handshakes atomic.Int64
}

func newRelay(t *testing.T, cert tls.Certificate) *relay {
	t.Helper()
	return newRelayAnswering(t, cert, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
}

// newRelayAnswering is a relay that answers every request with handler.
func newRelayAnswering(t *testing.T, cert tls.Certificate, handler http.HandlerFunc) *relay {
	t.Helper()
	r := &relay{}
	r.cert.Store(&cert)
	r.srv = httptest.NewUnstartedServer(handler)
	r.srv.TLS = &tls.Config{
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			r.handshakes.Add(1)
			return r.cert.Load(), nil
		},
	}
	// A refused handshake is what several tests are about; keep it out of
	// the test output.
	r.srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	r.srv.StartTLS()
	t.Cleanup(r.srv.Close)
	return r
}

func (r *relay) set(cert tls.Certificate) { r.cert.Store(&cert) }

func (r *relay) addr() string { return r.srv.Listener.Addr().String() }

// dialTo sends every connection to addr, whatever host the check names, so a
// check of relay.test:443 lands on the test server.
func dialTo(addr string) func(ctx context.Context, network, _ string) (net.Conn, error) {
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
}

func noProxy(*http.Request) (*url.URL, error) { return nil, nil }

// logRecorder collects what the checker logs.
type logRecorder struct {
	mu    sync.Mutex
	lines []string
}

func (l *logRecorder) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logRecorder) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// checkerFor checks relay.test:443 on r, trusting ca, at the fake time.
func checkerFor(r *relay, ca *testCA, logs *logRecorder) *relaycert.Checker {
	c := &relaycert.Checker{
		Host:    "relay.test:443",
		RootCAs: ca.pool,
		Now:     func() time.Time { return now },
		Proxy:   noProxy,
		Dial:    dialTo(r.addr()),
		Timeout: 5 * time.Second,
	}
	if logs != nil {
		c.Logf = logs.logf
	} else {
		c.Logf = func(string, ...any) {}
	}
	return c
}

func daysLeft(st model.RelayCert) string {
	if st.DaysLeft == nil {
		return "nil"
	}
	return fmt.Sprint(*st.DaysLeft)
}

func TestCheckReadsTheRelayCertificate(t *testing.T) {
	ca := newCA(t)
	notAfter := now.Add(60 * day)
	r := newRelay(t, ca.leaf(t, "relay.test", now.Add(-30*day), notAfter))

	st := checkerFor(r, ca, nil).Check(context.Background())

	if st.Level != relaycert.LevelOK || st.Error != "" {
		t.Fatalf("level/error = %q/%q, want ok with no error", st.Level, st.Error)
	}
	if st.Host != "relay.test:443" {
		t.Errorf("host = %q", st.Host)
	}
	if st.CheckedAt == nil || !st.CheckedAt.Equal(now) {
		t.Errorf("checked_at = %v, want the fake clock's %v", st.CheckedAt, now)
	}
	if st.NotAfter == nil || !st.NotAfter.Equal(notAfter) {
		t.Errorf("not_after = %v, want %v", st.NotAfter, notAfter)
	}
	if daysLeft(st) != "60" {
		t.Errorf("days_left = %s, want 60", daysLeft(st))
	}
}

func TestCheckSortsEachCertificateProblem(t *testing.T) {
	ca := newCA(t)
	cases := []struct {
		name      string
		cert      tls.Certificate
		level     string
		err       string
		daysLeft  string
		wantAfter bool
	}{
		{"ten days left", ca.leaf(t, "relay.test", now.Add(-80*day), now.Add(10*day)), relaycert.LevelSoon, "", "10", true},
		{"fourteen days left", ca.leaf(t, "relay.test", now.Add(-80*day), now.Add(14*day)), relaycert.LevelSoon, "", "14", true},
		{"fifteen days left", ca.leaf(t, "relay.test", now.Add(-80*day), now.Add(15*day)), relaycert.LevelOK, "", "15", true},
		{"expired", ca.leaf(t, "relay.test", now.Add(-92*day), now.Add(-2*day)), relaycert.LevelBad, relaycert.ErrExpired, "-2", true},
		// Days left round down: a day and a half gone is the second day gone.
		{"expired a day and a half ago", ca.leaf(t, "relay.test", now.Add(-90*day), now.Add(-36*time.Hour)), relaycert.LevelBad, relaycert.ErrExpired, "-2", true},
		{"not yet valid", ca.leaf(t, "relay.test", now.Add(day), now.Add(90*day)), relaycert.LevelBad, relaycert.ErrNotYetValid, "90", true},
		{"wrong host", ca.leaf(t, "other.test", now.Add(-day), now.Add(60*day)), relaycert.LevelBad, relaycert.ErrHostnameMismatch, "60", true},
		{"self-signed", selfSigned(t, "relay.test"), relaycert.LevelBad, relaycert.ErrUntrusted, "90", true},
		// Refused for a reason with no type of its own: still untrusted.
		{"unknown critical extension", ca.withCriticalExtension(t, "relay.test"), relaycert.LevelBad, relaycert.ErrUntrusted, "60", true},
		// The leaf is fine but the intermediate the relay sends is not.
		{"expired intermediate", ca.intermediate(t, now.Add(-400*day), now.Add(-day)).leaf(t, "relay.test", now.Add(-30*day), now.Add(60*day)), relaycert.LevelBad, relaycert.ErrExpired, "60", true},
		{"intermediate not yet valid", ca.intermediate(t, now.Add(day), now.Add(400*day)).leaf(t, "relay.test", now.Add(-30*day), now.Add(60*day)), relaycert.LevelBad, relaycert.ErrNotYetValid, "60", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRelay(t, tc.cert)
			st := checkerFor(r, ca, nil).Check(context.Background())
			if st.Level != tc.level || st.Error != tc.err {
				t.Fatalf("level/error = %q/%q, want %q/%q", st.Level, st.Error, tc.level, tc.err)
			}
			if got := daysLeft(st); got != tc.daysLeft {
				t.Errorf("days_left = %s, want %s", got, tc.daysLeft)
			}
			if (st.NotAfter != nil) != tc.wantAfter {
				t.Errorf("not_after = %v, want present=%v", st.NotAfter, tc.wantAfter)
			}
		})
	}
}

func TestUnreachableRelayIsUnknownNotBad(t *testing.T) {
	// A port nothing listens on: the Mac may simply be offline, which must not
	// raise a certificate warning.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	c := &relaycert.Checker{
		Host:    "relay.test:443",
		Now:     func() time.Time { return now },
		Proxy:   noProxy,
		Dial:    dialTo(addr),
		Timeout: 5 * time.Second,
		Logf:    func(string, ...any) {},
	}
	st := c.Check(context.Background())
	if st.Level != relaycert.LevelUnknown || st.Error != relaycert.ErrUnreachable {
		t.Fatalf("level/error = %q/%q, want unknown/unreachable", st.Level, st.Error)
	}
	if st.NotAfter != nil || st.DaysLeft != nil {
		t.Errorf("not_after/days_left = %v/%s, want none", st.NotAfter, daysLeft(st))
	}
	if st.CheckedAt == nil {
		t.Error("checked_at missing")
	}
}

func TestStatusBeforeTheFirstCheckIsUnknown(t *testing.T) {
	c := relaycert.New("relay.test:443")
	st := c.Status()
	if st.Level != relaycert.LevelUnknown || st.Error != "" || st.CheckedAt != nil {
		t.Fatalf("status = %+v, want unknown, unchecked", st)
	}
	if st.Host != "relay.test:443" {
		t.Errorf("host = %q", st.Host)
	}
}

func TestNewChecksAMinuteInThenEverySixHours(t *testing.T) {
	c := relaycert.New("relay.test")
	if c.Delay != time.Minute || c.Interval != 6*time.Hour {
		t.Fatalf("delay/interval = %s/%s, want 1m/6h", c.Delay, c.Interval)
	}
	if c.Host != "relay.test:443" {
		t.Errorf("host = %q, want the https port added", c.Host)
	}
}

func TestStatusKeepsTheLatestCheck(t *testing.T) {
	ca := newCA(t)
	r := newRelay(t, ca.leaf(t, "relay.test", now.Add(-day), now.Add(60*day)))
	c := checkerFor(r, ca, nil)
	c.Check(context.Background())
	r.set(ca.leaf(t, "relay.test", now.Add(-90*day), now.Add(-day)))
	c.Check(context.Background())

	if st := c.Status(); st.Level != relaycert.LevelBad || st.Error != relaycert.ErrExpired {
		t.Fatalf("status = %q/%q, want bad/expired", st.Level, st.Error)
	}
}

func TestLogsOneLineWhenTheLevelChanges(t *testing.T) {
	ca := newCA(t)
	r := newRelay(t, ca.leaf(t, "relay.test", now.Add(-day), now.Add(60*day)))
	logs := &logRecorder{}
	c := checkerFor(r, ca, logs)

	c.Check(context.Background()) // unknown -> ok
	c.Check(context.Background()) // ok, unchanged
	r.set(ca.leaf(t, "relay.test", now.Add(-80*day), now.Add(10*day)))
	c.Check(context.Background()) // ok -> soon
	c.Check(context.Background()) // soon, unchanged
	r.set(selfSigned(t, "relay.test"))
	c.Check(context.Background()) // soon -> bad

	lines := logs.all()
	if len(lines) != 3 {
		t.Fatalf("logged %d lines, want 3: %q", len(lines), lines)
	}
	for i, want := range []string{"-> ok", "-> soon", "-> bad"} {
		if !strings.Contains(lines[i], want) {
			t.Errorf("line %d = %q, want it to say %q", i, lines[i], want)
		}
	}
	// Only the fixed categories go out, never the TLS library's own text.
	for _, l := range lines {
		if strings.Contains(l, "x509") || strings.Contains(l, "tls:") {
			t.Errorf("log line carries raw error text: %q", l)
		}
	}
	for i, want := range []string{
		"relay cert relay.test:443: unknown -> ok (60 days left)",
		"relay cert relay.test:443: ok -> soon (10 days left)",
		"relay cert relay.test:443: soon -> bad (untrusted, 90 days left)",
	} {
		if lines[i] != want {
			t.Errorf("line %d = %q, want %q", i, lines[i], want)
		}
	}
}

func TestFailuresThatSayNothingAboutTheCertificateAreUnknown(t *testing.T) {
	plain := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	plain.Config.ErrorLog = log.New(io.Discard, "", 0)
	plain.Start()
	t.Cleanup(plain.Close)

	cases := []struct {
		name string
		dial func(ctx context.Context, network, addr string) (net.Conn, error)
		err  string
	}{
		{"no such name", func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.DNSError{Err: "no such host", Name: "relay.test", IsNotFound: true}
		}, relaycert.ErrUnreachable},
		{"no route", func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no route to host")}
		}, relaycert.ErrUnreachable},
		// Something answers, but not in TLS: a captive portal, a misrouted
		// port. Nothing to say about the certificate either way.
		{"not TLS", dialTo(plain.Listener.Addr().String()), relaycert.ErrOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &relaycert.Checker{
				Host:    "relay.test:443",
				Now:     func() time.Time { return now },
				Proxy:   noProxy,
				Dial:    tc.dial,
				Timeout: 5 * time.Second,
				Logf:    func(string, ...any) {},
			}
			st := c.Check(context.Background())
			if st.Level != relaycert.LevelUnknown || st.Error != tc.err {
				t.Fatalf("level/error = %q/%q, want unknown/%q", st.Level, st.Error, tc.err)
			}
			if st.NotAfter != nil || st.DaysLeft != nil {
				t.Errorf("not_after/days_left = %v/%s, want none", st.NotAfter, daysLeft(st))
			}
		})
	}
}

func TestARedirectingRelayStillHasItsCertificateRead(t *testing.T) {
	// Only the handshake matters: whatever the relay answers HEAD / with,
	// a redirect included, is not followed.
	ca := newCA(t)
	r := newRelayAnswering(t, ca.leaf(t, "relay.test", now.Add(-day), now.Add(60*day)),
		func(w http.ResponseWriter, req *http.Request) {
			http.Redirect(w, req, "/elsewhere", http.StatusFound)
		})

	st := checkerFor(r, ca, nil).Check(context.Background())
	if st.Level != relaycert.LevelOK || st.Error != "" {
		t.Fatalf("level/error = %q/%q, want ok", st.Level, st.Error)
	}
	if n := r.handshakes.Load(); n != 1 {
		t.Errorf("%d handshakes, want 1: the redirect was followed", n)
	}
}

// connectProxy is an HTTP proxy that tunnels CONNECT requests and remembers
// where each one went.
type connectProxy struct {
	srv     *httptest.Server
	mu      sync.Mutex
	targets []string
}

func newConnectProxy(t *testing.T, dialAddr string) *connectProxy {
	t.Helper()
	p := &connectProxy{}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodConnect {
			http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
			return
		}
		p.mu.Lock()
		p.targets = append(p.targets, req.Host)
		p.mu.Unlock()
		upstream, err := net.Dial("tcp", dialAddr)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			upstream.Close()
			http.Error(w, "no hijack", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		conn, buf, err := hj.Hijack()
		if err != nil {
			upstream.Close()
			return
		}
		go func() {
			defer upstream.Close()
			defer conn.Close()
			go io.Copy(upstream, bufio.NewReader(buf))
			io.Copy(conn, upstream)
		}()
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func TestCheckGoesThroughTheProxyLikeTheNodesOtherHTTPS(t *testing.T) {
	ca := newCA(t)
	r := newRelay(t, ca.leaf(t, "relay.test", now.Add(-day), now.Add(60*day)))
	proxy := newConnectProxy(t, r.addr())
	proxyURL, _ := url.Parse(proxy.srv.URL)

	c := checkerFor(r, ca, nil)
	c.Dial = nil
	c.Proxy = http.ProxyURL(proxyURL)
	st := c.Check(context.Background())

	if st.Level != relaycert.LevelOK {
		t.Fatalf("level/error = %q/%q, want ok through the proxy", st.Level, st.Error)
	}
	proxy.mu.Lock()
	defer proxy.mu.Unlock()
	if len(proxy.targets) != 1 || proxy.targets[0] != "relay.test:443" {
		t.Errorf("proxy saw CONNECT %q, want relay.test:443", proxy.targets)
	}
}

func TestRunChecksAfterTheDelayThenEachInterval(t *testing.T) {
	ca := newCA(t)
	r := newRelay(t, ca.leaf(t, "relay.test", now.Add(-day), now.Add(60*day)))
	c := checkerFor(r, ca, nil)
	c.Delay = time.Millisecond
	c.Interval = time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		c.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for r.handshakes.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("only %d checks ran", r.handshakes.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop when its context ended")
	}
	if st := c.Status(); st.Level != relaycert.LevelOK {
		t.Errorf("status after Run = %q", st.Level)
	}
}

func TestACancelledCheckKeepsThePreviousResult(t *testing.T) {
	ca := newCA(t)
	r := newRelay(t, ca.leaf(t, "relay.test", now.Add(-day), now.Add(60*day)))
	c := checkerFor(r, ca, nil)
	c.Check(context.Background())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.Check(ctx)
	if st := c.Status(); st.Level != relaycert.LevelOK {
		t.Fatalf("status after a cancelled check = %q/%q, want the earlier ok", st.Level, st.Error)
	}
}

func TestRunWaitsForTheDelay(t *testing.T) {
	ca := newCA(t)
	r := newRelay(t, ca.leaf(t, "relay.test", now.Add(-day), now.Add(60*day)))
	c := checkerFor(r, ca, nil)
	c.Delay = time.Hour
	c.Interval = time.Hour

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	c.Run(ctx)
	if n := r.handshakes.Load(); n != 0 {
		t.Fatalf("%d checks ran before the delay was up", n)
	}
}

func TestRunSpacesChecksByTheInterval(t *testing.T) {
	for _, tc := range []struct {
		name     string
		interval time.Duration
	}{
		{"an hour", time.Hour},
		{"none set, so six hours", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ca := newCA(t)
			r := newRelay(t, ca.leaf(t, "relay.test", now.Add(-day), now.Add(60*day)))
			c := checkerFor(r, ca, nil)
			c.Delay = time.Millisecond
			c.Interval = tc.interval

			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			c.Run(ctx)
			if n := r.handshakes.Load(); n != 1 {
				t.Fatalf("%d checks in 500 ms, want the first one only", n)
			}
		})
	}
}

func TestCurrentIsUnknownUntilACheckerIsSet(t *testing.T) {
	relaycert.SetGlobal(nil)
	t.Cleanup(func() { relaycert.SetGlobal(nil) })
	if st := relaycert.Current(); st.Level != relaycert.LevelUnknown {
		t.Fatalf("Current() with no checker = %+v, want unknown", st)
	}

	ca := newCA(t)
	r := newRelay(t, ca.leaf(t, "relay.test", now.Add(-80*day), now.Add(10*day)))
	c := checkerFor(r, ca, nil)
	relaycert.SetGlobal(c)
	c.Check(context.Background())
	if st := relaycert.Current(); st.Level != relaycert.LevelSoon {
		t.Fatalf("Current() = %q, want the checker's soon", st.Level)
	}
}

func TestTargetForUsesTheHTTPSRelayPhonesReach(t *testing.T) {
	cases := []struct {
		addr string
		port int
		want string
	}{
		{"registry.example.com", 443, "registry.example.com:443"},
		{"relay.example.com", 443, "relay.example.com:443"},
		// A plain-http registry endpoint is not what phones reach over TLS.
		{"203.0.113.10", 18080, relaycert.DefaultHost},
		{"", 443, relaycert.DefaultHost},
	}
	for _, tc := range cases {
		if got := relaycert.TargetFor(tc.addr, tc.port); got != tc.want {
			t.Errorf("TargetFor(%q, %d) = %q, want %q", tc.addr, tc.port, got, tc.want)
		}
	}
}
