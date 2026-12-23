package llm

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClientSendsProviderIdentityHeaders(t *testing.T) {
	var mu sync.Mutex
	var sessions []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		ua := r.Header.Get("User-Agent")
		session := r.Header.Get("x-opencode-session")
		if r.Header.Get("Authorization") != "Bearer fixture-key" || ua == "" || strings.HasPrefix(ua, "Go-http-client") || session == "" {
			t.Errorf("provider identity headers missing: ua=%q session=%q", ua, session)
			http.Error(w, "bad headers", http.StatusBadRequest)
			return
		}
		mu.Lock()
		sessions = append(sessions, session)
		mu.Unlock()
		fmt.Fprint(w, `{"model":"deepseek-v4.1-flash","choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	}))
	defer server.Close()
	t.Setenv("TEST_MODEL_KEY", "fixture-key")
	client, err := New(server.URL+"/v1", "TEST_MODEL_KEY", 2*time.Second, 1)
	if err != nil {
		t.Fatal(err)
	}
	req := Request{Model: "deepseek-v4.1-flash", Messages: []Message{{Role: "user", Content: "hi"}}, MaxTokens: 8}
	for range 2 {
		reply, err := client.Complete(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if reply.Model != "deepseek-v4.1-flash" || len(reply.Choices) != 1 || reply.Choices[0].Message.Content != "ok" {
			t.Fatalf("unexpected reply: %+v", reply)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sessions) != 2 || sessions[0] != sessions[1] {
		t.Fatalf("session is not stable: %v", sessions)
	}
}
