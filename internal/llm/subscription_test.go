package llm

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSubscriptionQuotaIsNotRetried(t *testing.T) {
	for _, tc := range []struct {
		code  string
		quota bool
		calls int
	}{{"NATIVE_QUOTA_EXHAUSTED", true, 1}, {"NATIVE_QUOTA_INSUFFICIENT", true, 1}, {"GATEWAY_BUSY", false, 3}} {
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"type":"rate_limit_error","code":"` + tc.code + `"}}`))
		}))
		t.Setenv("SUBSCRIPTION_TEST_KEY", "fixture")
		client, err := New(server.URL, "SUBSCRIPTION_TEST_KEY", 5*time.Second, 1)
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.Complete(t.Context(), Request{Model: "m", Messages: []Message{{Role: "user", Content: "x"}}})
		server.Close()
		quota := (*QuotaError)(nil)
		if got := errors.As(err, &quota); err == nil || got != tc.quota || calls != tc.calls {
			t.Errorf("%s: quota=%v calls=%d err=%v", tc.code, got, calls, err)
		}
		if quota != nil && !quota.ResetAt.IsZero() {
			t.Errorf("%s: invented a reset time", tc.code)
		}
	}
}
