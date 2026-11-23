package marketdata

import (
	"context"
	"time"
)

// retryPolicy is the shared HTTP retry policy. Jitter is derived from the
// retry index rather than entropy so a replay is deterministic.
type retryPolicy struct {
	attempts int
	baseMS   int64
	maxMS    int64
	jitter   bool
}

func (p retryPolicy) delayBeforeRetry(index int) time.Duration {
	shift := index
	if shift > 32 {
		shift = 32
	}
	grown := p.baseMS << shift
	if shift >= 63 || grown < 0 {
		grown = 1<<63 - 1
	}
	capped := grown
	if p.maxMS < capped {
		capped = p.maxMS
	}
	if p.jitter {
		capped = jitterDelay(capped, index)
	}
	return time.Duration(capped) * time.Millisecond
}

func jitterDelay(cap int64, retry int) int64 {
	if cap <= 0 {
		return 0
	}
	value := uint64(retry) + 0x9E3779B97F4A7C15
	value = (value ^ (value >> 30)) * 0xBF58476D1CE4E5B9
	value = (value ^ (value >> 27)) * 0x94D049BB133111EB
	value ^= value >> 31
	return int64(value % uint64(cap+1))
}

// retryDo runs operation until it succeeds or the policy is spent.
func retryDo(ctx context.Context, policy retryPolicy, operation func() error) error {
	attempts := policy.attempts
	if attempts < 1 {
		attempts = 1
	}
	for completed := 1; ; completed++ {
		err := operation()
		if err == nil {
			return nil
		}
		if completed >= attempts {
			return err
		}
		delay := policy.delayBeforeRetry(completed - 1)
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
}

// nextAttempt advances an attempt counter and reports whether another try is
// allowed.
func retryAllowed(policy retryPolicy, attempt *int) bool {
	*attempt = *attempt + 1
	return *attempt < policy.attempts
}
