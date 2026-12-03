// Package monitor watches the Slack presence of a user and reports changes
// to Telegram. It has no platform-specific code.
package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Presence is a Slack presence value.
type Presence string

const (
	Active Presence = "active"
	Away   Presence = "away"
)

// Checker reads the current presence.
type Checker interface {
	Check(ctx context.Context) (Presence, error)
}

// CheckError describes a failed presence check.
type CheckError struct {
	Code       string        // Slack error code or a local code such as invalid_response
	Permanent  bool          // a configuration problem that retrying will not fix
	RetryAfter time.Duration // 0 = no special delay (the next regular tick)
	Detail     string        // sanitized extra text, may be empty
}

func (e *CheckError) Error() string {
	if e.Detail != "" {
		return "slack: " + e.Code + ": " + e.Detail
	}
	return "slack: " + e.Code
}

// permanentCodes are Slack errors that mean "the token or user id is wrong".
var permanentCodes = map[string]bool{
	"not_authed": true, "invalid_auth": true, "account_inactive": true,
	"token_revoked": true, "token_expired": true, "missing_scope": true,
	"user_not_found": true,
}

var codeRe = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

const (
	defaultSlackURL = "https://slack.com"
	maxBody         = 64 << 10
)

// SlackChecker calls users.getPresence for UserID.
type SlackChecker struct {
	BaseURL string       // default https://slack.com (tests only)
	Token   string       // sent only in the Authorization header
	UserID  string       // always sent in the form body
	Client  *http.Client // default http.DefaultClient
}

type slackResp struct {
	OK       bool   `json:"ok"`
	Error    string `json:"error"`
	Presence string `json:"presence"`
}

// Check implements Checker. The ctx deadline is the request timeout.
func (c *SlackChecker) Check(ctx context.Context) (Presence, error) {
	base := c.BaseURL
	if base == "" {
		base = defaultSlackURL
	}
	client := c.Client
	if client == nil {
		client = http.DefaultClient
	}
	form := url.Values{"user": {c.UserID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(base, "/")+"/api/users.getPresence", strings.NewReader(form.Encode()))
	if err != nil {
		return "", &CheckError{Code: "request_failed", Detail: sanitize(err, c.Token)}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+c.Token)

	resp, err := client.Do(req)
	if err != nil {
		return "", &CheckError{Code: "request_failed", Detail: sanitize(err, c.Token)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return "", &CheckError{Code: "request_failed", Detail: sanitize(err, c.Token)}
	}

	retry := parseRetryAfter(resp.Header.Get("Retry-After"))
	var r slackResp
	jerr := json.Unmarshal(body, &r)
	if jerr == nil && !r.OK {
		code := r.Error
		if !codeRe.MatchString(code) {
			code = "unknown_error"
		}
		ce := &CheckError{Code: code, Permanent: permanentCodes[code]}
		if code == "ratelimited" {
			ce.RetryAfter = retry
		}
		return "", ce
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return "", &CheckError{Code: "ratelimited", RetryAfter: retry}
	}
	if resp.StatusCode != http.StatusOK {
		return "", &CheckError{Code: "http_" + strconv.Itoa(resp.StatusCode)}
	}
	if jerr != nil {
		return "", &CheckError{Code: "invalid_json"}
	}
	switch p := Presence(r.Presence); p {
	case Active, Away:
		return p, nil
	}
	return "", &CheckError{Code: "invalid_response"}
}

// parseRetryAfter reads a Retry-After value in seconds; anything else is 0.
func parseRetryAfter(h string) time.Duration {
	n, err := strconv.ParseInt(strings.TrimSpace(h), 10, 32)
	if err != nil {
		return 0
	}
	return clampRetry(time.Duration(n) * time.Second)
}

// IsPermanent reports whether err is a permanent Slack configuration error
// and returns its code.
func IsPermanent(err error) (string, bool) {
	var ce *CheckError
	if errors.As(err, &ce) && ce.Permanent {
		return ce.Code, true
	}
	return "", false
}

func fatalError(code string) error {
	return fmt.Errorf("slack: %s (check WAKELET_SLACK_TOKEN and WAKELET_SLACK_USER_ID)", code)
}
