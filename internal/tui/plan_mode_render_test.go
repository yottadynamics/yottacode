package tui

import (
	"strings"
	"testing"
)

func TestPlanApprovalCardsHaveNoPopupCloseGlyph(t *testing.T) {
	for _, card := range []struct {
		name   string
		render func(int) string
	}{
		{"exit", func(width int) string { return renderPlanApprovalCard(width) }},
		{"enter", func(width int) string { return renderEnterPlanApprovalCard(width) }},
	} {
		t.Run(card.name, func(t *testing.T) {
			first := strings.SplitN(stripANSI(card.render(80)), "\n", 2)[0]
			if strings.Contains(first, "×") {
				t.Fatalf("plan approval top border should not include a close glyph: %q", first)
			}
		})
	}
}
