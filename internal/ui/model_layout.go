package ui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
)

func (m *AppModel) applyLayoutWidths() {
	mw := m.mainColumnWidth()
	m.renderer.SetWidth(mw)
	m.compactRdr.SetWidth(mw)
	if m.usageTracker != nil {
		m.usageTracker.SetWidth(mw)
	}
}

func (m *AppModel) showStatusRail() bool {
	if m.width < minWidthStatusRail {
		return false
	}
	if m.width-statusRailWidth-1 < 48 {
		return false
	}
	return true
}

func (m *AppModel) mainColumnWidth() int {
	if !m.showStatusRail() {
		return m.width
	}
	return m.width - statusRailWidth - 1
}

func truncateForPanel(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 3 {
		return ""
	}
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}

func (m *AppModel) renderTodoPanel(width int) string {
	if len(m.todoItems) == 0 {
		return ""
	}
	theme := GetTheme()
	var b strings.Builder
	b.WriteString(lipgloss.NewStyle().Foreground(theme.Secondary).Bold(true).Render("Todos"))
	b.WriteByte('\n')
	n := min(len(m.todoItems), maxTodoPanelLines)
	for i := 0; i < n; i++ {
		it := m.todoItems[i]
		sym := "[ ]"
		switch it.Status {
		case "completed":
			sym = "[X]"
		case "in_progress":
			sym = "[~]"
		}
		line := fmt.Sprintf("%s %s", sym, truncateForPanel(it.Content, max(8, width-8)))
		b.WriteString(lipgloss.NewStyle().Foreground(theme.Text).Render(line))
		if i < n-1 {
			b.WriteByte('\n')
		}
	}
	body := b.String()
	return renderContentBlock(body, width, WithAlign(lipgloss.Left), WithBorderColor(theme.Muted))
}

func (m *AppModel) renderStatusRail() string {
	theme := GetTheme()
	muted := lipgloss.NewStyle().Foreground(theme.Muted).Width(statusRailWidth).Align(lipgloss.Right)
	text := lipgloss.NewStyle().Foreground(theme.Text).Width(statusRailWidth).Align(lipgloss.Right)
	small := lipgloss.NewStyle().Foreground(theme.VeryMuted).Width(statusRailWidth).Align(lipgloss.Right)

	var lines []string
	lines = append(lines, small.Render("session"))
	lines = append(lines, muted.Render(m.sessionStart.Format("15:04:05")))

	if m.usageTracker != nil {
		st := m.usageTracker.GetSessionStats()
		if st.RequestCount > 0 {
			lines = append(lines, text.Render(fmt.Sprintf("Σ %s", formatTokK(st.TotalInputTokens))))
			lines = append(lines, text.Render(fmt.Sprintf("  %s", formatTokK(st.TotalOutputTokens))))
		} else {
			lines = append(lines, muted.Render("Σ —"))
		}
	} else {
		lines = append(lines, muted.Render("Σ n/a"))
	}

	lines = append(lines, "")
	lines = append(lines, small.Render("step"))
	if m.state == stateWorking || (m.stepInTokens+m.stepOutTokens > 0) {
		lines = append(lines, text.Render(fmt.Sprintf("in %s", formatTokK(m.stepInTokens))))
		lines = append(lines, text.Render(fmt.Sprintf("out %s", formatTokK(m.stepOutTokens))))
	} else {
		lines = append(lines, muted.Render("—"))
	}

	lines = append(lines, "")
	lines = append(lines, small.Render("round"))
	if m.lastLLMIn+m.lastLLMOut > 0 {
		lines = append(lines, text.Render(fmt.Sprintf("%s/%s", formatTokK(m.lastLLMIn), formatTokK(m.lastLLMOut))))
	} else {
		lines = append(lines, muted.Render("—"))
	}

	lines = append(lines, "")
	lines = append(lines, small.Render("sub"))
	switch {
	case m.subagentWorking:
		lines = append(lines, muted.Render("…"))
	case m.lastSubagentUsage != nil:
		u := m.lastSubagentUsage
		lines = append(lines, text.Render(fmt.Sprintf("%s/%s", formatTokK(u.InputTokens), formatTokK(u.OutputTokens))))
	default:
		lines = append(lines, muted.Render("—"))
	}

	return strings.Join(lines, "\n")
}

func formatTokK(n int) string {
	if n >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fK", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}
