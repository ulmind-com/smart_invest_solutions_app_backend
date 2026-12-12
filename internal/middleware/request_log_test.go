package middleware

import (
	"net/url"
	"strings"
	"testing"
)

// The request log carries the query string, and /cron/run takes its secret there for schedulers
// that cannot send a header. These assert the value never survives into the logged line.
func TestTheCronSecretNeverReachesTheRequestLog(t *testing.T) {
	for _, param := range []string{"secret", "key", "token", "password", "pin", "otp", "API_KEY"} {
		raw := url.Values{param: {"s3cret-value"}}.Encode()
		got := redactQuery(raw)
		if strings.Contains(got, "s3cret-value") {
			t.Errorf("%s= leaked into the log line: %s", param, got)
		}
		if !strings.Contains(got, "redacted") {
			t.Errorf("%s= was dropped rather than masked: %s", param, got)
		}
	}
}

func TestOrdinaryQueryParametersAreStillLogged(t *testing.T) {
	got := redactQuery("page=2&window=30&search=ADM-7F3K9Q")
	for _, want := range []string{"page=2", "window=30", "search=ADM-7F3K9Q"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in %q", want, got)
		}
	}
}

// A secret alongside readable parameters must not take them down with it, and vice versa.
func TestOnlyTheSensitiveValueIsMasked(t *testing.T) {
	got := redactQuery("secret=abc123&kind=life")
	if strings.Contains(got, "abc123") {
		t.Errorf("secret leaked: %s", got)
	}
	if !strings.Contains(got, "kind=life") {
		t.Errorf("readable parameter lost: %s", got)
	}
}

// A query that will not parse cannot be checked for secrets, so none of it is logged.
func TestAnUnparsableQueryIsDroppedWholesale(t *testing.T) {
	got := redactQuery("secret=abc%ZZ")
	if strings.Contains(got, "abc") {
		t.Errorf("unparsable query was logged as-is: %s", got)
	}
}
