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

	cut := text.Bytes(s, headBudget, tailBudget)
	marker := fmt.Sprintf("[tau: %d of %d lines elided]", countLines(cut.Elided), countLines(s))

	return cut.Block(marker), true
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
