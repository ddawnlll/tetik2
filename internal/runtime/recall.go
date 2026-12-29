package runtime

import (
	"context"
	"strings"

	"tetik/internal/guard"
	"tetik/internal/learning"
)

const recallTokenBudget = 600

// recallBlock renders confirmed lessons compatible with the BTCUSDT Trader
// prompt, newest first. Altcoin-only lessons (such as btc_aligned) are excluded.
// It never changes admission, sizing or guard state. The evidence counters are
// left out, because they must not influence the Trader. The block is a complete
// prefix of the list, so no lesson is cut in the middle.
func (s *shadow) recallBlock(ctx context.Context) string {
	if s.db == nil {
		return ""
	}
	var nowMS int64
	if s.now != nil {
		nowMS = s.now().UnixMilli()
	}
	lessons, err := learning.RecallableForUniverse(ctx, s.db, "", guard.Symbol, nowMS, 100)
	if err != nil {
		return ""
	}
	header := "## Recalled lessons (budget: 600 tokens, newest first)\nLessons were confirmed by a pre-registered experiment. They are evidence, not orders. Re-check the current dossier before acting.\n"
	if tokens(header) > recallTokenBudget {
		return ""
	}
	text := header
	for _, l := range lessons {
		line := "- id=" + itoa(l.ID) + " status=" + l.Status + " scope=" + singleLine(l.Scope) + " " + singleLine(l.Text) + "\n"
		if tokens(text+line) > recallTokenBudget {
			break
		}
		text += line
	}
	if text == header {
		return ""
	}
	return text
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// tokens deliberately over-estimates at four characters per token because the
// provider tokenizer is unavailable offline.
func tokens(s string) int {
	return (len([]rune(s)) + 3) / 4
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	negative := n < 0
	if negative {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if negative {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
