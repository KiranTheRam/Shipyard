package tui

import "github.com/charmbracelet/lipgloss"

var (
	bgColor    = lipgloss.Color("#101010")
	textColor  = lipgloss.Color("252")
	mutedColor = lipgloss.Color("241")
	errorColor = lipgloss.Color("196")
)

var (
	appStyle = lipgloss.NewStyle().
			Foreground(textColor).
			Background(bgColor)

	headerStyle = lipgloss.NewStyle().
			Foreground(textColor).
			Bold(true).
			Padding(0, 1).
			MarginBottom(1)

	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("15")).
			Background(lipgloss.Color("62")).
			Padding(0, 1).
			MarginBottom(1)

	subtitleStyle = lipgloss.NewStyle().
			Foreground(mutedColor)

	tabStyle = lipgloss.NewStyle().
			Foreground(mutedColor).
			Padding(0, 1)

	activeTabStyle = tabStyle.Copy().
			Foreground(textColor).
			Underline(true).
			Bold(true)

	labelStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("86")).
			Bold(true)

	valueStyle = lipgloss.NewStyle().
			Foreground(textColor)

	selectedStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("170")).
			Bold(true)

	helpStyle = lipgloss.NewStyle().
			Foreground(mutedColor).
			Italic(true)
)
