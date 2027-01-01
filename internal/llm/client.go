// Package llm provides a bounded, credential-safe chat completion client.
package llm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Message is one wire-format chat message, including optional tool results and
// provider reasoning fields that multi-turn thinking models require echoed back.
type Message struct {
	Role             string          `json:"role"`
	Content          string          `json:"content"`
	ReasoningContent string          `json:"reasoning_content,omitempty"`
	ReasoningDetails json.RawMessage `json:"reasoning_details,omitempty"`
	ToolCalls        []ToolCall      `json:"tool_calls,omitempty"`
	ToolCallID       string          `json:"tool_call_id,omitempty"`
}

// FunctionCall contains the provider's original JSON argument string.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolCall is a provider function invocation.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// Request is the OpenAI-compatible wire request used by the Trader and desk.
type Request struct {
	Model           string            `json:"model"`
	Messages        []Message         `json:"messages"`
	Tools           []json.RawMessage `json:"tools,omitempty"`
	ResponseFormat  json.RawMessage   `json:"response_format,omitempty"`
	ReasoningEffort string            `json:"reasoning_effort,omitempty"`
	MaxTokens       int               `json:"max_tokens,omitempty"`
}

// OpenCodeBilling holds real subscription/allowance accounting returned by the
// OpenCode Go gateway on every completion.
type OpenCodeBilling struct {
	BillingSource string  `json:"billing_source"`
	ListCost      float64 `json:"list_cost"`
	Allowance     float64 `json:"allowance"`
}

// Reply contains the assistant turn and provider-reported usage.
type Reply struct {
	Model   string `json:"model"`
	Choices []struct {
		Message      Message `json:"message"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		Input        uint64 `json:"prompt_tokens"`
		Output       uint64 `json:"completion_tokens"`
		InputDetails struct {
			Cached uint64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		OutputDetails struct {
			Reasoning uint64 `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
		CacheHit uint64           `json:"prompt_cache_hit_tokens"`
		Cost     *float64         `json:"cost,omitempty"`
		OpenCode *OpenCodeBilling `json:"opencode,omitempty"`
	} `json:"usage"`
	Latency time.Duration `json:"-"`
}

// ErrUnusableReply marks an HTTP 200 whose content cannot be used. The provider
// has billed it, so Complete also returns whatever usage it could read.
var ErrUnusableReply = errors.New("unusable model reply")

// QuotaError reports a used-up plan allowance. It holds no provider text.
type QuotaError struct {
	Limit   string    // "5h", "weekly", "monthly" or "unknown"
	ResetAt time.Time // zero when the provider does not say
}

func (e *QuotaError) Error() string {
	if e.ResetAt.IsZero() {
		return "model provider HTTP 429: " + e.Limit + " usage limit"
	}
	return "model provider HTTP 429: " + e.Limit + " usage limit until " + e.ResetAt.UTC().Format(time.RFC3339)
}

// quotaError recognizes the gateway's plan limit, which no short retry can cure.
func quotaError(body []byte, wait time.Duration) error {
	var reply struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
		Metadata struct {
			Limit string `json:"limitName"`
		} `json:"metadata"`
	}
	if json.Unmarshal(body, &reply) != nil || reply.Error.Type != "GoUsageLimitError" {
		return nil
	}
	limit := "unknown"
	switch reply.Metadata.Limit {
	case "weekly", "monthly":
		limit = reply.Metadata.Limit
	case "rolling", "5h":
		limit = "5h"
	}
	return &QuotaError{Limit: limit, ResetAt: time.Now().Add(wait)}
}

// subscriptionQuota recognizes the Gemini app gateway's used-up subscription. It
// sends no reset time, so an immediate retry is pointless.
func subscriptionQuota(body []byte) bool {
	var reply struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	return json.Unmarshal(body, &reply) == nil && (reply.Error.Code == "NATIVE_QUOTA_EXHAUSTED" || reply.Error.Code == "NATIVE_QUOTA_INSUFFICIENT")
}

// Client bounds concurrent requests and shares HTTP connections across wakes.
type Client struct {
	endpoint, keyEnv string
	session          string
	http             *http.Client
	permits          chan struct{}
}

// New creates a client that reads credentials from the environment at call time.
func New(baseURL, keyEnv string, timeout time.Duration, parallel int) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return nil, errors.New("invalid model provider URL")
	}
	if timeout <= 0 || parallel < 1 || parallel > 128 || keyEnv == "" {
		return nil, errors.New("invalid model client limits")
	}
	var session [16]byte
	if _, err := rand.Read(session[:]); err != nil {
		return nil, errors.New("invalid model client session")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/chat/completions"
	return &Client{endpoint: u.String(), keyEnv: keyEnv, session: hex.EncodeToString(session[:]), http: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, permits: make(chan struct{}, parallel)}, nil
}

// Complete returns one validated assistant message. Only explicit throttling
// is retried. Gateways may fail after the provider has processed a request.
func (c *Client) Complete(ctx context.Context, req Request) (Reply, error) {
	var result Reply
	if req.Model == "" || len(req.Messages) == 0 {
		return result, errors.New("empty model request")
	}
	select {
	case c.permits <- struct{}{}:
		defer func() { <-c.permits }()
	case <-ctx.Done():
		return result, ctx.Err()
	}
	key := os.Getenv(c.keyEnv)
	if key == "" {
		return result, errors.New("model provider credential missing")
	}
	body, err := json.Marshal(req)
	if err != nil {
		return result, errors.New("invalid model request")
	}
	start := time.Now()
	for attempt := 0; attempt < 3; attempt++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
		if err != nil {
			return result, errors.New("invalid model request")
		}
		request.Header.Set("Authorization", "Bearer "+key)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("User-Agent", "tetik-llm/0.1")
		request.Header.Set("x-opencode-session", c.session)
		resp, err := c.http.Do(request)
		if err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			return result, errors.New("model provider transport failed")
		}
		if resp.StatusCode != http.StatusOK {
			problem, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusTooManyRequests && subscriptionQuota(problem) {
				return result, &QuotaError{Limit: "unknown"}
			}
			if attempt == 2 || resp.StatusCode != 429 {
				return result, fmt.Errorf("model provider HTTP %d", resp.StatusCode)
			}
			delay := time.Duration(1<<attempt) * 250 * time.Millisecond
			if v, err := strconv.ParseUint(resp.Header.Get("Retry-After"), 10, 32); err == nil {
				if v > 30 {
					if err := quotaError(problem, time.Duration(v)*time.Second); err != nil {
						return result, err
					}
					return result, fmt.Errorf("model provider HTTP %d", resp.StatusCode)
				}
				delay = max(delay, time.Duration(v)*time.Second)
			}
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return result, ctx.Err()
			}
			continue
		}
		const maxReply = 8 << 20
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
		_ = resp.Body.Close()
		result.Latency = time.Since(start)
		if err != nil {
			if ctx.Err() != nil {
				return Reply{}, ctx.Err()
			}
			return Reply{}, errors.New("model provider transport failed")
		}
		if len(data) > maxReply {
			return Reply{}, fmt.Errorf("%w: response too large", ErrUnusableReply)
		}
		if json.Unmarshal(data, &result) != nil {
			return Reply{}, fmt.Errorf("%w: invalid response", ErrUnusableReply)
		}
		if len(result.Choices) != 1 {
			return result, fmt.Errorf("%w: expected one choice", ErrUnusableReply)
		}
		msg := result.Choices[0].Message
		if msg.Role != "assistant" || msg.Content == "" && len(msg.ToolCalls) == 0 {
			return result, fmt.Errorf("%w: invalid assistant message", ErrUnusableReply)
		}
		ids := make(map[string]bool, len(msg.ToolCalls))
		for _, call := range msg.ToolCalls {
			args := strings.TrimSpace(call.Function.Arguments)
			if call.ID == "" || ids[call.ID] || call.Type != "function" || call.Function.Name == "" || !strings.HasPrefix(args, "{") || !json.Valid([]byte(args)) {
				return result, fmt.Errorf("%w: invalid tool call", ErrUnusableReply)
			}
			ids[call.ID] = true
		}
		return result, nil
	}
	return result, errors.New("model provider retries exhausted")
}
