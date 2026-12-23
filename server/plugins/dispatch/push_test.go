package dispatch

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/model"
)

const phoneA = "aa11bb22cc33dd44ee55ff6677889900aa11bb22cc33dd44ee55ff6677889900"
const phoneB = "0011223344556677889900aabbccddeeff0011223344556677889900aabbccdd"

func writeKey(t *testing.T, dir string) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := os.WriteFile(filepath.Join(dir, "AuthKey_KEY123ABCD.p8"), pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return k
}

type apnsCall struct {
	path, auth, topic, pushType string
	body                        map[string]any
}

func fakeAPNs(t *testing.T, status func(path string) (int, string)) (*httptest.Server, *[]apnsCall, *sync.Mutex) {
	var mu sync.Mutex
	calls := []apnsCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		calls = append(calls, apnsCall{r.URL.Path, r.Header.Get("authorization"), r.Header.Get("apns-topic"), r.Header.Get("apns-push-type"), body})
		mu.Unlock()
		code, reason := status(r.URL.Path)
		w.WriteHeader(code)
		if reason != "" {
			io.WriteString(w, `{"reason":"`+reason+`"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls, &mu
}

func TestPushWithoutAKeySendsNothing(t *testing.T) {
	p := NewPusher(t.TempDir(), t.Logf)
	if err := p.Register(PushDevice{Token: phoneA}); err != nil {
		t.Fatal(err)
	}
	if st := p.Status(); st.Ready || st.Phones != 1 || !strings.Contains(st.Problem, "AuthKey") {
		t.Fatalf("status %+v", st)
	}
	if _, err := p.Notify(context.Background(), "助手", "x"); err != errNoKey {
		t.Fatalf("notify without key: %v", err)
	}
	if err := p.Register(PushDevice{Token: "not-a-token"}); err == nil {
		t.Fatal("a bad token was kept")
	}
}

func TestPushReachesApplesFormatAndForgetsGonePhones(t *testing.T) {
	dir := t.TempDir()
	k := writeKey(t, dir)
	srv, calls, mu := fakeAPNs(t, func(path string) (int, string) {
		if strings.HasSuffix(path, phoneB) {
			return http.StatusGone, "Unregistered"
		}
		return http.StatusOK, ""
	})
	p := NewPusher(dir, t.Logf)
	p.hosts = map[string]string{"production": srv.URL, "sandbox": srv.URL + "/sb"}
	if err := p.Register(PushDevice{Token: strings.ToUpper(phoneA), Env: "production", DeviceID: "d1"}); err != nil {
		t.Fatal(err)
	}
	if err := p.Register(PushDevice{Token: phoneB, Env: "sandbox", DeviceID: "d2"}); err != nil {
		t.Fatal(err)
	}
	if st := p.Status(); !st.Ready || st.KeyID != "KEY123ABCD" || st.Phones != 2 {
		t.Fatalf("status %+v", st)
	}

	n, err := p.Notify(context.Background(), "助手", "Windows 上那个对话做完了：\n改了 3 个文件。")
	if err != nil || n != 1 {
		t.Fatalf("sent %d %v", n, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*calls) != 2 {
		t.Fatalf("calls %+v", *calls)
	}
	var prod apnsCall
	for _, c := range *calls {
		if c.path == "/3/device/"+phoneA {
			prod = c
		}
	}
	if prod.topic != "com.chengxu.renwocun" || prod.pushType != "alert" {
		t.Fatalf("headers %+v", prod)
	}
	aps := prod.body["aps"].(map[string]any)
	alert := aps["alert"].(map[string]any)
	if alert["title"] != "助手" || alert["body"] != "Windows 上那个对话做完了： 改了 3 个文件。" || prod.body["open"] != "dispatch" {
		t.Fatalf("payload %+v", prod.body)
	}
	// The provider token: ES256 by the key, with the team and key ids.
	jwt := strings.TrimPrefix(prod.auth, "bearer ")
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt %q", jwt)
	}
	enc := base64.RawURLEncoding
	head, _ := enc.DecodeString(parts[0])
	claims, _ := enc.DecodeString(parts[1])
	sig, _ := enc.DecodeString(parts[2])
	if !strings.Contains(string(head), `"kid":"KEY123ABCD"`) || !strings.Contains(string(claims), `"iss":"9TB3SB6632"`) {
		t.Fatalf("jwt %s %s", head, claims)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(&k.PublicKey, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("signature does not verify")
	}
	// The sandbox phone said it is gone: forgotten, also after a restart.
	if st := NewPusher(dir, nil).Status(); st.Phones != 1 {
		t.Fatalf("after gone: %+v", st)
	}
}

func TestOnlyWhatATaskBringsReachesThePhone(t *testing.T) {
	var mu sync.Mutex
	var told []string
	llm := &fakeLLM{reply: func(n int, msgs []Message) Message {
		l := last(msgs)
		switch {
		case n == 1:
			return Message{Role: "assistant", ToolCalls: []ToolCall{call("c1", "start_task", map[string]any{
				"host": "win", "cwd": "C:/src/app", "prompt": "跑测试"})}}
		case l.Role == "user" && strings.Contains(l.Content, "系统通知"):
			return Message{Role: "assistant", Content: "Windows 上测试都过了。"}
		}
		return Message{Role: "assistant", Content: "好，派出去了。"}
	}}
	ag := newFakeAgents()
	d, err := New(Options{
		Dir: t.TempDir(), LLM: llm, Hosts: testHosts, Agents: ag,
		Settings: func() Settings { return Settings{APIKey: "k"} },
		PollWait: 50 * time.Millisecond, RetryAfter: 10 * time.Millisecond, Logf: t.Logf,
		Notify: func(text string) { mu.Lock(); told = append(told, text); mu.Unlock() },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	d.Post("", "Windows 上跑一下测试，直接做")
	waitSays(t, d, "派出去了")
	mu.Lock()
	if len(told) != 0 {
		t.Fatalf("the owner's own turn was pushed: %q", told)
	}
	mu.Unlock()
	ag.views <- &agents.View{
		Thread: &model.AgentThread{ID: "th1", Status: "idle", Pending: []model.AgentPending{}},
		Events: []model.AgentEvent{ev(1, model.AgentEvTurnDone, map[string]any{"result": "都通过"})},
	}
	waitSays(t, d, "测试都过了")
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(told) != 1 || told[0] != "Windows 上测试都过了。" {
		t.Fatalf("pushed %q", told)
	}
}
