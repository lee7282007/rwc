package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"time"
)

// LogNotifier always runs, so an outage is on record even with no channel set up.
type LogNotifier struct{}

func (LogNotifier) Notify(_ context.Context, a Alert) error {
	log.Printf("watch: %s (owners %d)", a.Text(), len(a.OwnerPhones))
	return nil
}

// WebhookNotifier posts to a group robot. 企业微信 and 钉钉 both accept
// {"msgtype":"text","text":{"content":...}}, so one shape covers both.
type WebhookNotifier struct {
	URL    string
	Client *http.Client
}

func (n *WebhookNotifier) Notify(ctx context.Context, a Alert) error {
	body, _ := json.Marshal(map[string]any{
		"msgtype": "text",
		"text":    map[string]string{"content": a.Text()},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := n.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("webhook: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("webhook: HTTP %d: %s", resp.StatusCode, raw)
	}
	// Both robots answer 200 even when they refuse the message.
	var reply struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if json.Unmarshal(raw, &reply) == nil && reply.ErrCode != 0 {
		return fmt.Errorf("webhook: robot error %d: %s", reply.ErrCode, reply.ErrMsg)
	}
	return nil
}

// TemplateSender sends a templated SMS.
type TemplateSender interface {
	SendTemplate(phone, templateID string, params []string) error
}

// SMSNotifier texts each owner when a node goes offline. The template takes
// two parameters: the node name and the minutes offline. Recoveries are not
// texted — good news isn't worth what an SMS costs.
type SMSNotifier struct {
	Sender     TemplateSender
	TemplateID string
}

func (n *SMSNotifier) Notify(_ context.Context, a Alert) error {
	if a.Kind != KindOffline {
		return nil
	}
	minutes := strconv.Itoa(int(a.Downtime.Minutes()))
	var errs []error
	for _, phone := range a.OwnerPhones {
		if err := n.Sender.SendTemplate(phone, n.TemplateID, []string{a.NodeName, minutes}); err != nil {
			errs = append(errs, fmt.Errorf("sms to %s: %w", maskPhone(phone), err))
		}
	}
	return errors.Join(errs...)
}

func maskPhone(p string) string {
	if len(p) < 7 {
		return "***"
	}
	return p[:3] + "****" + p[len(p)-4:]
}

// Multi delivers to every notifier and succeeds if any real channel did, so a
// broken webhook doesn't stop the SMS, and vice versa.
type Multi []Notifier

func (m Multi) Notify(ctx context.Context, a Alert) error {
	var errs []error
	delivered := false
	for _, n := range m {
		if err := n.Notify(ctx, a); err != nil {
			errs = append(errs, err)
			continue
		}
		if _, isLog := n.(LogNotifier); !isLog {
			delivered = true
		}
	}
	if delivered || len(errs) == 0 {
		return nil
	}
	return errors.Join(errs...)
}
