package monitor

import (
	"errors"
	"net/url"
	"strings"
	"time"
)

// maxRetryAfter caps server-provided retry delays.
const maxRetryAfter = time.Hour

// sanitize turns err into text that is safe to log: for net/http errors it
// keeps only the operation and the underlying error (never the URL, which may
// contain a token), and it masks every non-empty secret in the result.
func sanitize(err error, secrets ...string) string {
	msg := err.Error()
	var ue *url.Error
	if errors.As(err, &ue) {
		msg = ue.Op + ": " + ue.Err.Error()
	}
	return mask(msg, secrets...)
}

// mask replaces every non-empty secret in s with "***".
func mask(s string, secrets ...string) string {
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "***")
		}
	}
	return s
}

// clampRetry bounds a retry delay to [0, maxRetryAfter].
func clampRetry(d time.Duration) time.Duration {
	switch {
	case d < 0:
		return 0
	case d > maxRetryAfter:
		return maxRetryAfter
	}
	return d
}
