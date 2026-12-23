// Package relaycert watches the TLS certificate of the relay (中转) phones
// back up through when they are away from home.
//
// When that certificate lapsed in October 2026 nothing said so: phones off
// Wi-Fi stopped backing up for two days. The node now checks it the way a
// phone would — a full TLS handshake to the relay, verified against the
// system's roots — and reports the result in /api/system/status, so the
// desktop and the phone can warn while there is still time to renew it.
package relaycert

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// DefaultHost is the relay phones reach when the node knows no other.
const DefaultHost = "registry.example.com:443"

// SoonDays is how close to expiry a certificate starts to warn.
const SoonDays = 14

// Levels.
const (
	LevelOK      = "ok"
	LevelSoon    = "soon"
	LevelBad     = "bad"
	LevelUnknown = "unknown"
)

// Error categories. Only these go out: the TLS library's own messages can
// carry local details that have no business in a status anyone can read.
const (
	ErrExpired          = "expired"
	ErrNotYetValid      = "not_yet_valid"
	ErrHostnameMismatch = "hostname_mismatch"
	ErrUntrusted        = "untrusted"
	ErrUnreachable      = "unreachable"
	ErrOther            = "other"
)

// Checker checks one relay's certificate and keeps the latest result.
type Checker struct {
	// Host is the host:port phones reach the relay on.
	Host string
	// RootCAs is what the certificate must chain to; nil means the system's
	// roots, the ones a phone trusts.
	RootCAs *x509.CertPool
	// Now is the clock certificates are judged by; nil means time.Now.
	Now func() time.Time
	// Proxy picks the proxy for the check; nil means http.ProxyFromEnvironment,
	// as the node's other outbound HTTPS (the registry client) uses.
	Proxy func(*http.Request) (*url.URL, error)
	// Dial opens connections; nil means a plain net.Dialer. Tests point it at
	// a local server.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// Timeout bounds one check; zero means 30 seconds.
	Timeout time.Duration
	// Delay is how long Run waits before the first check, Interval how long
	// between checks after that.
	Delay, Interval time.Duration
	// Logf receives the one line logged when the level changes; nil means
	// log.Printf.
	Logf func(format string, args ...any)

	mu   sync.Mutex
	last model.RelayCert
}

// New returns a checker for host (port 443 when it names none) that Run
// checks a minute after start and every six hours after that.
func New(host string) *Checker {
	return &Checker{Host: withPort(host), Delay: time.Minute, Interval: 6 * time.Hour}
}

// TargetFor is the host:port to check for the public endpoint the node
// reports to the registry for phones. Phones speak TLS to it only on 443
// (the app builds https:// for that port alone); anything else is not the
// relay phones use, so the default relay is checked instead.
func TargetFor(publicAddress string, publicPort int) string {
	if publicAddress == "" || publicPort != 443 {
		return DefaultHost
	}
	return net.JoinHostPort(publicAddress, "443")
}

func withPort(host string) string {
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host
	}
	return net.JoinHostPort(host, "443")
}

// Run checks after Delay and then every Interval until ctx ends.
func (c *Checker) Run(ctx context.Context) {
	wait := c.Delay
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		c.Check(ctx)
		wait = c.Interval
		if wait <= 0 {
			wait = 6 * time.Hour
		}
	}
}

// Status is the latest check, or an unknown level before the first one.
func (c *Checker) Status() model.RelayCert {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last.Level == "" {
		return model.RelayCert{Level: LevelUnknown, Host: c.Host}
	}
	return c.last
}

// Check checks the certificate now, keeps the result and returns it. A check
// cut short by ctx (the node shutting down) keeps the previous result.
func (c *Checker) Check(ctx context.Context) model.RelayCert {
	st := c.probe(ctx)
	if ctx.Err() != nil {
		return c.Status()
	}
	c.mu.Lock()
	prev := c.last.Level
	if prev == "" {
		prev = LevelUnknown
	}
	c.last = st
	c.mu.Unlock()
	if st.Level != prev {
		c.logf("relay cert %s: %s -> %s%s", st.Host, prev, st.Level, detail(st))
	}
	return st
}

// detail is the parenthesised part of the level-change log line.
func detail(st model.RelayCert) string {
	switch {
	case st.Error != "" && st.DaysLeft != nil:
		return " (" + st.Error + ", " + strconv.Itoa(*st.DaysLeft) + " days left)"
	case st.Error != "":
		return " (" + st.Error + ")"
	case st.DaysLeft != nil:
		return " (" + strconv.Itoa(*st.DaysLeft) + " days left)"
	}
	return ""
}

func (c *Checker) probe(ctx context.Context) model.RelayCert {
	now := c.now()
	st := model.RelayCert{Host: c.Host, CheckedAt: &now}

	proxy := c.Proxy
	if proxy == nil {
		proxy = http.ProxyFromEnvironment
	}
	dial := c.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 15 * time.Second}).DialContext
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	tr := &http.Transport{
		Proxy:       proxy,
		DialContext: dial,
		// Full verification, as a phone does: system roots, the relay's name,
		// and the validity window judged by Now.
		TLSClientConfig:     &tls.Config{RootCAs: c.RootCAs, Time: c.Now},
		TLSHandshakeTimeout: timeout,
		DisableKeepAlives:   true,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// Only the handshake matters; HEAD / is the smallest request that makes
	// one, and whatever the relay answers to it is fine.
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "https://"+c.Host+"/", nil)
	if err != nil {
		st.Error, st.Level = ErrOther, LevelUnknown
		return st
	}
	resp, err := client.Do(req)
	if err != nil {
		var leaf *x509.Certificate
		st.Error, leaf = classify(err, now)
		describe(&st, leaf, now)
		st.Level = levelFor(st.Error, st.DaysLeft)
		return st
	}
	resp.Body.Close()
	if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
		st.Error, st.Level = ErrOther, LevelUnknown
		return st
	}
	describe(&st, resp.TLS.PeerCertificates[0], now)
	st.Level = levelFor("", st.DaysLeft)
	return st
}

func describe(st *model.RelayCert, leaf *x509.Certificate, now time.Time) {
	if leaf == nil {
		return
	}
	notAfter := leaf.NotAfter.UTC()
	days := int(math.Floor(leaf.NotAfter.Sub(now).Hours() / 24))
	st.NotAfter, st.DaysLeft = &notAfter, &days
}

func levelFor(category string, daysLeft *int) string {
	switch category {
	case "":
		if daysLeft != nil && *daysLeft > SoonDays {
			return LevelOK
		}
		return LevelSoon
	case ErrExpired, ErrNotYetValid, ErrHostnameMismatch, ErrUntrusted:
		return LevelBad
	}
	// Unreachable, or a failure that says nothing about the certificate.
	return LevelUnknown
}

// classify sorts a failed check into a category, and returns the relay's
// certificate when it presented one.
func classify(err error, now time.Time) (string, *x509.Certificate) {
	var leaf *x509.Certificate
	var verr *tls.CertificateVerificationError
	if errors.As(err, &verr) && len(verr.UnverifiedCertificates) > 0 {
		leaf = verr.UnverifiedCertificates[0]
	}

	// The validity window first: the system verifier on macOS reports some
	// date problems without a typed error.
	if leaf != nil && verr != nil {
		if now.Before(leaf.NotBefore) {
			return ErrNotYetValid, leaf
		}
		if now.After(leaf.NotAfter) {
			return ErrExpired, leaf
		}
	}
	var invalid x509.CertificateInvalidError
	var hostErr x509.HostnameError
	var authErr x509.UnknownAuthorityError
	var rootsErr x509.SystemRootsError
	switch {
	case errors.As(err, &invalid):
		if invalid.Reason == x509.Expired {
			// An intermediate's window, the leaf's being fine.
			if invalid.Cert != nil && now.Before(invalid.Cert.NotBefore) {
				return ErrNotYetValid, leaf
			}
			return ErrExpired, leaf
		}
		return ErrUntrusted, leaf
	case errors.As(err, &hostErr):
		return ErrHostnameMismatch, leaf
	case errors.As(err, &authErr), errors.As(err, &rootsErr):
		return ErrUntrusted, leaf
	case verr != nil:
		// Verification failed some other way: a phone would refuse it too.
		return ErrUntrusted, leaf
	}
	if unreachable(err) {
		return ErrUnreachable, nil
	}
	return ErrOther, nil
}

// unreachable reports whether err means the relay could not be reached at
// all: no network, no name, nothing listening, the proxy refusing, or no
// answer in time.
func unreachable(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && (opErr.Op == "dial" || opErr.Op == "proxyconnect" ||
		opErr.Op == "read" || opErr.Op == "write") {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Checker) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

var (
	globalMu sync.RWMutex
	global   *Checker
)

// SetGlobal makes c the checker Current reports; nil clears it.
func SetGlobal(c *Checker) {
	globalMu.Lock()
	defer globalMu.Unlock()
	global = c
}

// Current is the global checker's latest result, or an unknown level when
// there is none.
func Current() model.RelayCert {
	globalMu.RLock()
	c := global
	globalMu.RUnlock()
	if c == nil {
		return model.RelayCert{Level: LevelUnknown}
	}
	return c.Status()
}
