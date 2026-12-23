package dispatch

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// What the assistant has to say while the phone app is closed reaches the
// owner as an Apple push notification. The node sends it straight to Apple
// (APNs) with the account's own key: the owner puts the AuthKey_<KEYID>.p8
// downloaded from Apple's developer site in <state>/dispatch. Without one,
// nothing is sent and everything else works as before.

const (
	apnsTeamID   = "9TB3SB6632"           // the app's Apple team
	apnsTopic    = "com.chengxu.renwocun" // the app's bundle id
	apnsProd     = "https://api.push.apple.com"
	apnsSandbox  = "https://api.sandbox.push.apple.com"
	maxPushBody  = 180 // runes shown in the notification
	maxPushPhone = 10
)

// PushDevice is one phone that asked to be told.
type PushDevice struct {
	Token    string    `json:"token"`
	Env      string    `json:"env"` // production (TestFlight, App Store) or sandbox
	DeviceID string    `json:"device_id,omitempty"`
	Updated  time.Time `json:"updated"`
}

// apnsConfig overrides the defaults above, from <dir>/apns.json.
type apnsConfig struct {
	TeamID string `json:"team_id"`
	KeyID  string `json:"key_id"`
	Topic  string `json:"topic"`
}

// Pusher keeps the phones and sends to them.
type Pusher struct {
	dir  string
	http *http.Client
	// hosts are the APNs addresses by environment; tests point them at a
	// test server.
	hosts map[string]string
	logf  func(string, ...any)

	mu      sync.Mutex
	devices []PushDevice
	jwt     string
	jwtAt   time.Time
	jwtKey  string // which key signed it
}

func NewPusher(dir string, logf func(string, ...any)) *Pusher {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	p := &Pusher{dir: dir, logf: logf, http: &http.Client{Timeout: 20 * time.Second},
		hosts: map[string]string{"production": apnsProd, "sandbox": apnsSandbox}}
	if b, err := os.ReadFile(p.devicesFile()); err == nil {
		_ = json.Unmarshal(b, &p.devices)
	}
	return p
}

func (p *Pusher) devicesFile() string { return filepath.Join(p.dir, "push-devices.json") }

var tokenRe = regexp.MustCompile(`^[0-9a-fA-F]{32,200}$`)

// Register remembers a phone's token, replacing what the same device gave
// before.
func (p *Pusher) Register(d PushDevice) error {
	if p == nil {
		return errors.New("这台电脑上没有推送")
	}
	d.Token = strings.ToLower(strings.TrimSpace(d.Token))
	if !tokenRe.MatchString(d.Token) {
		return errors.New("推送令牌格式不对")
	}
	if d.Env != "sandbox" {
		d.Env = "production"
	}
	d.Updated = time.Now().UTC()
	p.mu.Lock()
	defer p.mu.Unlock()
	kept := []PushDevice{d}
	for _, x := range p.devices {
		if x.Token == d.Token || (d.DeviceID != "" && x.DeviceID == d.DeviceID) {
			continue
		}
		kept = append(kept, x)
	}
	if len(kept) > maxPushPhone {
		kept = kept[:maxPushPhone]
	}
	p.devices = kept
	return p.saveLocked()
}

func (p *Pusher) saveLocked() error {
	if err := ensureDir(p.dir); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(p.devices, "", "  ")
	tmp := p.devicesFile() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p.devicesFile())
}

// PushStatus is what the settings show.
type PushStatus struct {
	Ready   bool   `json:"ready"` // a key is in place
	KeyID   string `json:"key_id,omitempty"`
	Phones  int    `json:"phones"` // phones that asked to be told
	Problem string `json:"problem,omitempty"`
}

func (p *Pusher) Status() PushStatus {
	if p == nil {
		return PushStatus{Problem: "这台电脑上没有推送"}
	}
	p.mu.Lock()
	n := len(p.devices)
	p.mu.Unlock()
	cfg, _, err := p.key()
	if err != nil {
		return PushStatus{Phones: n, Problem: err.Error()}
	}
	return PushStatus{Ready: true, KeyID: cfg.KeyID, Phones: n}
}

var errNoKey = errors.New("还没放苹果推送密钥（AuthKey_….p8）")

// key finds the .p8 key and what goes with it.
func (p *Pusher) key() (apnsConfig, *ecdsa.PrivateKey, error) {
	cfg := apnsConfig{TeamID: apnsTeamID, Topic: apnsTopic}
	if b, err := os.ReadFile(filepath.Join(p.dir, "apns.json")); err == nil {
		var o apnsConfig
		if json.Unmarshal(b, &o) == nil {
			if o.TeamID != "" {
				cfg.TeamID = o.TeamID
			}
			if o.Topic != "" {
				cfg.Topic = o.Topic
			}
			cfg.KeyID = o.KeyID
		}
	}
	files, _ := filepath.Glob(filepath.Join(p.dir, "AuthKey_*.p8"))
	if len(files) == 0 {
		return cfg, nil, errNoKey
	}
	f := files[len(files)-1]
	if cfg.KeyID == "" {
		cfg.KeyID = strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "AuthKey_"), ".p8")
	}
	raw, err := os.ReadFile(f)
	if err != nil {
		return cfg, nil, err
	}
	blk, _ := pem.Decode(raw)
	if blk == nil {
		return cfg, nil, errors.New("推送密钥文件读不出来，要的是从苹果下载的原文件")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return cfg, nil, fmt.Errorf("推送密钥读不出来：%w", err)
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return cfg, nil, errors.New("推送密钥不是苹果的那种（要 ES256）")
	}
	return cfg, ek, nil
}

// token is the provider token APNs wants, renewed every 50 minutes (Apple
// takes one up to an hour old and refuses renewing more than every 20).
func (p *Pusher) token(cfg apnsConfig, k *ecdsa.PrivateKey) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.jwt != "" && p.jwtKey == cfg.KeyID && time.Since(p.jwtAt) < 50*time.Minute {
		return p.jwt, nil
	}
	enc := base64.RawURLEncoding
	head, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": cfg.KeyID})
	now := time.Now()
	claims, _ := json.Marshal(map[string]any{"iss": cfg.TeamID, "iat": now.Unix()})
	signing := enc.EncodeToString(head) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, k, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	p.jwt, p.jwtAt, p.jwtKey = signing+"."+enc.EncodeToString(sig), now, cfg.KeyID
	return p.jwt, nil
}

// Notify tells every phone. It returns how many took it; a phone Apple says
// is gone is forgotten.
func (p *Pusher) Notify(ctx context.Context, title, body string) (int, error) {
	cfg, k, err := p.key()
	if err != nil {
		return 0, err
	}
	p.mu.Lock()
	devices := append([]PushDevice(nil), p.devices...)
	p.mu.Unlock()
	if len(devices) == 0 {
		return 0, nil
	}
	jwt, err := p.token(cfg, k)
	if err != nil {
		return 0, err
	}
	body = oneLine(truncate(strings.TrimSpace(body), maxPushBody))
	payload, _ := json.Marshal(map[string]any{
		"aps": map[string]any{
			"alert":     map[string]string{"title": title, "body": body},
			"sound":     "default",
			"thread-id": "dispatch",
		},
		"open": "dispatch",
	})
	sent := 0
	var gone []string
	var lastErr error
	for _, d := range devices {
		status, reason, err := p.send(ctx, cfg, jwt, d, payload)
		switch {
		case err != nil:
			lastErr = err
		case status == http.StatusOK:
			sent++
		case status == http.StatusGone || reason == "BadDeviceToken" || reason == "Unregistered" || reason == "DeviceTokenNotForTopic":
			gone = append(gone, d.Token)
		default:
			if reason == "ExpiredProviderToken" || reason == "InvalidProviderToken" {
				p.mu.Lock()
				p.jwt = ""
				p.mu.Unlock()
			}
			lastErr = fmt.Errorf("苹果推送返回 %d %s", status, reason)
		}
	}
	if len(gone) > 0 {
		p.mu.Lock()
		kept := p.devices[:0]
		for _, x := range p.devices {
			drop := false
			for _, g := range gone {
				drop = drop || x.Token == g
			}
			if !drop {
				kept = append(kept, x)
			}
		}
		p.devices = kept
		_ = p.saveLocked()
		p.mu.Unlock()
	}
	if sent == 0 && lastErr != nil {
		return 0, lastErr
	}
	return sent, nil
}

func (p *Pusher) send(ctx context.Context, cfg apnsConfig, jwt string, d PushDevice, payload []byte) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.hosts[d.Env]+"/3/device/"+d.Token, bytes.NewReader(payload))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("authorization", "bearer "+jwt)
	req.Header.Set("apns-topic", cfg.Topic)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-priority", "10")
	req.Header.Set("content-type", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	var e struct {
		Reason string `json:"reason"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = json.Unmarshal(raw, &e)
	return resp.StatusCode, e.Reason, nil
}
