package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Notifier delivers one text message.
type Notifier interface {
	Notify(ctx context.Context, text string) error
}

// SendError is a failed Telegram delivery.
type SendError struct {
	Msg        string
	RetryAfter time.Duration // 0 = none
}

func (e *SendError) Error() string { return e.Msg }

const (
	defaultTelegramURL = "https://api.telegram.org"
	telegramTimeout    = 10 * time.Second
)

// TelegramNotifier sends plain-text messages through the Bot API.
type TelegramNotifier struct {
	Token   string
	ChatID  string
	BaseURL string       // default https://api.telegram.org (tests only)
	Client  *http.Client // default http.DefaultClient
}

type telegramResp struct {
	OK          bool   `json:"ok"`
	Description string `json:"description"`
	Parameters  struct {
		RetryAfter int64 `json:"retry_after"`
	} `json:"parameters"`
}

// Notify implements Notifier.
func (n *TelegramNotifier) Notify(ctx context.Context, text string) error {
	base := n.BaseURL
	if base == "" {
		base = defaultTelegramURL
	}
	client := n.Client
	if client == nil {
		client = http.DefaultClient
	}
	ctx, cancel := context.WithTimeout(ctx, telegramTimeout)
	defer cancel()

	form := url.Values{"chat_id": {n.ChatID}, "text": {text}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(base, "/")+"/bot"+n.Token+"/sendMessage", strings.NewReader(form.Encode()))
	if err != nil {
		return &SendError{Msg: "telegram: " + sanitize(err, n.Token, n.ChatID)}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return &SendError{Msg: "telegram: " + sanitize(err, n.Token, n.ChatID)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return &SendError{Msg: "telegram: " + sanitize(err, n.Token, n.ChatID)}
	}

	var r telegramResp
	if json.Unmarshal(body, &r) != nil {
		return &SendError{
			Msg:        fmt.Sprintf("telegram: unexpected HTTP status %d", resp.StatusCode),
			RetryAfter: retryFor(resp, 0),
		}
	}
	if r.OK {
		return nil
	}
	desc := mask(r.Description, n.Token, n.ChatID)
	if desc == "" {
		desc = "error"
	}
	if len(desc) > 200 {
		desc = desc[:200]
	}
	return &SendError{
		Msg:        fmt.Sprintf("telegram: %s (HTTP %d)", desc, resp.StatusCode),
		RetryAfter: retryFor(resp, r.Parameters.RetryAfter),
	}
}

// retryFor picks the retry delay for HTTP 429 or an explicit retry_after.
func retryFor(resp *http.Response, seconds int64) time.Duration {
	if seconds > 0 {
		if seconds > int64(maxRetryAfter/time.Second) {
			return maxRetryAfter
		}
		return time.Duration(seconds) * time.Second
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return parseRetryAfter(resp.Header.Get("Retry-After"))
	}
	return 0
}
