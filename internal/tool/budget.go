package tool

import (
	"fmt"
	"strings"

	"github.com/xrzks/tau/internal/text"
)

// Truncate applies the output budget.
func Truncate(s string, budget int, isError bool) (string, bool) {
	if budget <= 0 || len(s) <= budget {
		return s, false
	}

	headBudget, tailBudget := budget/2, budget-budget/2
	if isError {
		// Errors live at the end, so give the tail the larger share.
		headBudget = budget / 4
		tailBudget = budget - headBudget
	}

	head, tail := text.HeadTail(s, headBudget, tailBudget)
	elided := s[len(head) : len(s)-len(tail)]

	marker := fmt.Sprintf("[tau: %d of %d lines elided]", countLines(elided), countLines(s))

	var b strings.Builder
	if head != "" {
		b.WriteString(head)
		if !strings.HasSuffix(head, "\n") {
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(marker)
	b.WriteString("\n")
	if tail != "" {
		b.WriteString("\n")
		b.WriteString(tail)
	}

	return b.String(), true
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}

	return n
}
