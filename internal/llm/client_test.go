package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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

func TestClientWireContractReasoningEffortAndResponseFormat(t *testing.T) {
	var seenBodies []map[string]any
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		mu.Lock()
		seenBodies = append(seenBodies, body)
		mu.Unlock()
		fmt.Fprint(w, `{"model":"muse-ember-1.1","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"action\":\"wait\"}"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
	}))
	defer server.Close()
	t.Setenv("TEST_MODEL_KEY", "fixture-key")
	client, err := New(server.URL+"/v1", "TEST_MODEL_KEY", 2*time.Second, 1)
	if err != nil {
		t.Fatal(err)
	}
	schema := json.RawMessage(`{"type":"json_schema","json_schema":{"name":"paper_candidate_decision","strict":true,"schema":{"type":"object"}}}`)
	for _, effort := range []string{"low", "high", "max"} {
		reply, err := client.Complete(t.Context(), Request{
			Model:           "muse-ember-1.1",
			Messages:        []Message{{Role: "user", Content: "evaluate"}},
			ReasoningEffort: effort,
			ResponseFormat:  schema,
			MaxTokens:       128,
		})
		if err != nil {
			t.Fatalf("effort %s failed: %v", effort, err)
		}
		if reply.Choices[0].FinishReason != "stop" {
			t.Fatalf("unexpected finish_reason: %+v", reply.Choices[0])
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seenBodies) != 3 {
		t.Fatalf("expected 3 wire bodies, got %d", len(seenBodies))
	}
	for i, want := range []string{"low", "high", "max"} {
		if got, _ := seenBodies[i]["reasoning_effort"].(string); got != want {
			t.Fatalf("call %d reasoning_effort = %q, want %q", i, got, want)
		}
		rf, ok := seenBodies[i]["response_format"].(map[string]any)
		if !ok || rf["type"] != "json_schema" {
			t.Fatalf("call %d missing response_format: %#v", i, seenBodies[i]["response_format"])
		}
	}
}

func TestClientWireContractToolTurnsTruncationAndModelDrift(t *testing.T) {
	var callNum atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch callNum.Add(1) {
		case 1:
			// Valid tool turn with silent model drift.
			fmt.Fprint(w, `{"model":"deepseek-v4.1-flash-20261214","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_state","arguments":"{}"}}]}}],"usage":{"prompt_tokens":50,"completion_tokens":12}}`)
		case 2:
			// Length-truncated reply.
			fmt.Fprint(w, `{"model":"deepseek-v4.1-flash","choices":[{"finish_reason":"length","message":{"role":"assistant","content":"{\"action\":\"appr"}}],"usage":{"prompt_tokens":60,"completion_tokens":1200}}`)
		case 3:
			// Invalid tool call JSON -> ErrUnusableReply while preserving billed usage!
			fmt.Fprint(w, `{"model":"deepseek-v4.1-flash","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"call_bad","type":"function","function":{"name":"place_order","arguments":"not-json"}}]}}],"usage":{"prompt_tokens":75,"completion_tokens":25}}`)
		default:
			// Duplicate tool call IDs -> ErrUnusableReply.
			fmt.Fprint(w, `{"model":"deepseek-v4.1-flash","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"dup","type":"function","function":{"name":"get_state","arguments":"{}"}},{"id":"dup","type":"function","function":{"name":"get_state","arguments":"{}"}}]}}],"usage":{"prompt_tokens":80,"completion_tokens":30}}`)
		}
	}))
	defer server.Close()
	t.Setenv("TEST_MODEL_KEY", "fixture-key")
	client, err := New(server.URL+"/v1", "TEST_MODEL_KEY", 2*time.Second, 1)
	if err != nil {
		t.Fatal(err)
	}
	req := Request{
		Model:    "deepseek-v4.1-flash",
		Messages: []Message{{Role: "user", Content: "check"}},
		Tools:    []json.RawMessage{json.RawMessage(`{"type":"function","function":{"name":"get_state"}}`)},
	}

	// 1. Valid tool turn + model drift preserved.
	r1, err := client.Complete(t.Context(), req)
	if err != nil {
		t.Fatalf("valid tool turn failed: %v", err)
	}
	if r1.Model != "deepseek-v4.1-flash-20261214" || len(r1.Choices[0].Message.ToolCalls) != 1 || r1.Choices[0].Message.ToolCalls[0].Function.Name != "get_state" {
		t.Fatalf("unexpected tool turn reply: %+v", r1)
	}

	// 2. Truncation finish_reason == "length" preserved for fail-closed callers.
	r2, err := client.Complete(t.Context(), req)
	if err != nil {
		t.Fatalf("truncated reply failed transport: %v", err)
	}
	if r2.Choices[0].FinishReason != "length" {
		t.Fatalf("finish_reason = %q, want length", r2.Choices[0].FinishReason)
	}

	// 3. Invalid tool arguments -> ErrUnusableReply WITH usage preserved.
	r3, err := client.Complete(t.Context(), req)
	if !errors.Is(err, ErrUnusableReply) || r3.Usage.Input != 75 || r3.Usage.Output != 25 {
		t.Fatalf("expected ErrUnusableReply with usage (75,25), got err=%v usage=%+v", err, r3.Usage)
	}

	// 4. Duplicate tool call IDs -> ErrUnusableReply.
	r4, err := client.Complete(t.Context(), req)
	if !errors.Is(err, ErrUnusableReply) || r4.Usage.Input != 80 {
		t.Fatalf("expected ErrUnusableReply for duplicate tool ids, got err=%v usage=%+v", err, r4.Usage)
	}
}

func TestClientPreservesReasoningFieldsAndOpenCodeBilling(t *testing.T) {
	var echoed map[string]any
	var call atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if call.Add(1) == 2 {
			echoed = body
			fmt.Fprint(w, `{"model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}],"usage":{"prompt_tokens":20,"completion_tokens":5,"cost":0,"opencode":{"billing_source":"go","list_cost":0.0002,"allowance":0.00012}}}`)
			return
		}
		fmt.Fprint(w, `{"model":"deepseek-v4.1-flash","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","reasoning_content":"step-by-step thought","tool_calls":[{"id":"c1","type":"function","function":{"name":"get_state","arguments":"{}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":15,"completion_tokens_details":{"reasoning_tokens":9},"cost":0,"opencode":{"billing_source":"go","list_cost":0.0002343,"allowance":0.00014058}}}`)
	}))
	defer server.Close()
	t.Setenv("TEST_MODEL_KEY", "fixture-key")
	client, err := New(server.URL+"/v1", "TEST_MODEL_KEY", 2*time.Second, 1)
	if err != nil {
		t.Fatal(err)
	}
	r1, err := client.Complete(t.Context(), Request{Model: "deepseek-v4.1-flash", ReasoningEffort: "high", Messages: []Message{{Role: "user", Content: "check"}}})
	if err != nil {
		t.Fatal(err)
	}
	msg1 := r1.Choices[0].Message
	if msg1.ReasoningContent != "step-by-step thought" {
		t.Fatalf("reasoning_content lost: %+v", msg1)
	}
	if r1.Usage.OutputDetails.Reasoning != 9 || r1.Usage.OpenCode == nil || r1.Usage.OpenCode.BillingSource != "go" || r1.Usage.Cost == nil || *r1.Usage.Cost != 0 {
		t.Fatalf("OpenCode billing/reasoning usage lost: %+v", r1.Usage)
	}
	if _, err := client.Complete(t.Context(), Request{
		Model: "deepseek-v4.1-flash",
		Messages: []Message{
			{Role: "user", Content: "check"},
			msg1,
			{Role: "tool", ToolCallID: "c1", Content: "{}"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	msgs, _ := echoed["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("expected 3 echoed messages, got %d", len(msgs))
	}
	asst, _ := msgs[1].(map[string]any)
	if asst["reasoning_content"] != "step-by-step thought" {
		t.Fatalf("reasoning_content not echoed back: %#v", asst)
	}
}

func TestClientWireContractRetriesAndErrors(t *testing.T) {
	t.Setenv("TEST_MODEL_KEY", "fixture-key")

	t.Run("retries_429_then_succeeds", func(t *testing.T) {
		var attempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if attempts.Add(1) < 2 {
				http.Error(w, "busy", http.StatusTooManyRequests)
				return
			}
			fmt.Fprint(w, `{"model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"recovered"}}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`)
		}))
		defer server.Close()
		client, err := New(server.URL+"/v1", "TEST_MODEL_KEY", 2*time.Second, 1)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := client.Complete(t.Context(), Request{Model: "deepseek-v4.1-flash", Messages: []Message{{Role: "user", Content: "hi"}}})
		if err != nil || reply.Choices[0].Message.Content != "recovered" || attempts.Load() != 2 {
			t.Fatalf("retry failed: reply=%+v err=%v attempts=%d", reply, err, attempts.Load())
		}
	})

	for _, code := range []int{502, 503, 504} {
		t.Run(fmt.Sprintf("no_replay_after_%d", code), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(code)
			}))
			defer server.Close()
			client, err := New(server.URL, "TEST_MODEL_KEY", 2*time.Second, 1)
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.Complete(t.Context(), Request{Model: "test", Messages: []Message{{Role: "user", Content: "hi"}}})
			if err == nil || calls.Load() != 1 {
				t.Fatalf("err=%v calls=%d", err, calls.Load())
			}
		})
	}
	t.Run("names_a_used_up_plan_once", func(t *testing.T) {
		var attempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			w.Header().Set("Retry-After", "230680")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"type":"GoUsageLimitError","message":"workspace secret"},"metadata":{"limitName":"weekly"}}`))
		}))
		defer server.Close()
		client, err := New(server.URL+"/v1", "TEST_MODEL_KEY", 2*time.Second, 1)
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.Complete(t.Context(), Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
		var quota *QuotaError
		if !errors.As(err, &quota) || quota.Limit != "weekly" || time.Until(quota.ResetAt) < 64*time.Hour || attempts.Load() != 1 || strings.Contains(err.Error(), "secret") {
			t.Fatalf("err=%v attempts=%d", err, attempts.Load())
		}
	})
	t.Run("does_not_retry_400_or_large_retry_after", func(t *testing.T) {
		var attempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) == 1 {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Retry-After", "120")
			http.Error(w, "rate limited", http.StatusTooManyRequests)
		}))
		defer server.Close()
		client, err := New(server.URL+"/v1", "TEST_MODEL_KEY", 2*time.Second, 1)
		if err != nil {
			t.Fatal(err)
		}
		req := Request{Model: "deepseek-v4.1-flash", Messages: []Message{{Role: "user", Content: "hi"}}}
		if _, err := client.Complete(t.Context(), req); err == nil || !strings.Contains(err.Error(), "HTTP 400") || attempts.Load() != 1 {
			t.Fatalf("HTTP 400 should not retry: err=%v attempts=%d", err, attempts.Load())
		}
		if _, err := client.Complete(t.Context(), req); err == nil || !strings.Contains(err.Error(), "HTTP 429") || attempts.Load() != 2 {
			t.Fatalf("large Retry-After should fail fast: err=%v attempts=%d", err, attempts.Load())
		}
	})
}
