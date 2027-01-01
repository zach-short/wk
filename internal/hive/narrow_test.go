package hive

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/zach-short/wk/internal/wk"
)

func TestViewDrawsInANarrowPane(t *testing.T) {
	report := wk.Report{Base: "main", Worktrees: []wk.ReportItem{{
		Path: ".claude/worktrees/wk-101", Branch: "wk/101", Head: "abc1234", Verdict: wk.Kept, Reasons: []string{"2 changed files"},
	}}}
	for width := 1; width <= 40; width++ {
		model, _ := New(func() (wk.Report, error) { return report, nil }, time.Second).Update(tea.WindowSizeMsg{Width: width, Height: 20})
		model, _ = model.Update(reportMsg{report: report})
		_ = model.View()
	}
}
