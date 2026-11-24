package runtime

import (
	"context"
	"sort"
	"strings"

	"tetik/internal/learning"
)

const recallTokenBudget = 600

// recallBlock renders supported owner-reviewed lessons for the Trader prompt.
// It never changes admission, sizing or guard state. Ordering is deterministic:
// stronger evidence first, then the newest lesson. The block is a complete
// prefix of that ranking, so it never includes a weaker lesson while dropping
// a stronger one.
func (s *shadow) recallBlock(ctx context.Context) string {
	if s.db == nil {
		return ""
	}
	lessons, err := learning.Recall(ctx, s.db, "", 100)
	if err != nil {
		return ""
	}
	ranked := make([]learning.Lesson, 0, len(lessons))
	for _, l := range lessons {
		if l.Status == "supported" || l.Status == "core" {
			ranked = append(ranked, l)
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].Confidence != ranked[j].Confidence {
			return ranked[i].Confidence > ranked[j].Confidence
		}
		if ranked[i].Support != ranked[j].Support {
			return ranked[i].Support > ranked[j].Support
		}
		return ranked[i].ID > ranked[j].ID
	})
	header := "## Recalled lessons (budget: 600 tokens, best first)\nLessons are past owner-reviewed evidence, not orders. Re-check the current dossier before acting.\n"
	if tokens(header) > recallTokenBudget {
		return ""
	}
	text := header
	for _, l := range ranked {
		line := "- id=" + itoa(l.ID) + " status=" + l.Status + " scope=" + singleLine(l.Scope) +
			" support=" + itoa(int64(l.Support)) + " contradict=" + itoa(int64(l.Contradict)) + " " + singleLine(l.Text) + "\n"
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
