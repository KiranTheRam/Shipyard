package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"shipyard/internal/config"
	"shipyard/internal/docker"
)

type tab int

const (
	tabOverview tab = iota
	tabDeploy
)

type refreshLoadedMsg struct {
	containers []docker.Container
	snapshots  []docker.HostSnapshot
	at         time.Time
}

type refreshProgressMsg struct {
	status string
}

type refreshStartedMsg struct {
	stream <-chan tea.Msg
}

type actionDoneMsg struct {
	action string
	target string
	err    error
}

type deployDoneMsg struct {
	host    string
	project string
	err     error
}

type setupTestDoneMsg struct {
	summary string
	err     error
}

type setupSaveDoneMsg struct {
	err error
}

type logLineMsg struct {
	line string
	err  error
	done bool
}

type pollMsg time.Time

type spinnerTickMsg time.Time

type confirmAction struct {
	action    string
	container docker.Container
}

type deployForm struct {
	hostIndex   int
	focus       int
	project     textinput.Model
	composePath textinput.Model
	envPath     textinput.Model
	deploying   bool
}

type setupForm struct {
	active     bool
	focus      int
	name       textinput.Model
	address    textinput.Model
	tailscale  textinput.Model
	user       textinput.Model
	remoteDir  textinput.Model
	testing    bool
	saving     bool
	testStatus string
}

type logView struct {
	active    bool
	container docker.Container
	lines     []string
	err       string
	cancel    context.CancelFunc
	stream    <-chan docker.LogMessage
}

type Model struct {
	cfg         *config.Config
	manager     *docker.Manager
	width       int
	height      int
	activeTab   tab
	loading     bool
	containers  []docker.Container
	snapshots   []docker.HostSnapshot
	filterIndex int
	showAll     bool
	cursor      int
	scroll      int
	status      string
	lastRefresh time.Time
	spinner     int
	confirm     *confirmAction
	deploy      deployForm
	logs        logView
	setup       setupForm
	refreshCh   <-chan tea.Msg
}

func Run(cfg *config.Config, manager *docker.Manager) error {
	model := newModel(cfg, manager)
	program := tea.NewProgram(model, tea.WithAltScreen())
	_, err := program.Run()
	return err
}

func newModel(cfg *config.Config, manager *docker.Manager) Model {
	project := textinput.New()
	project.Placeholder = "project-name"
	project.Prompt = ""
	project.CharLimit = 80
	project.Width = 36

	composePath := textinput.New()
	composePath.Placeholder = "/path/to/docker-compose.yml"
	composePath.Prompt = ""
	composePath.CharLimit = 240
	composePath.Width = 36

	envPath := textinput.New()
	envPath.Placeholder = "/path/to/.env (optional)"
	envPath.Prompt = ""
	envPath.CharLimit = 240
	envPath.Width = 36

	setupName := textinput.New()
	setupName.Placeholder = "e.g. asuna"
	setupName.Prompt = ""
	setupName.CharLimit = 80
	setupName.Width = 36

	setupAddress := textinput.New()
	setupAddress.Placeholder = "e.g. asuna or 192.168.1.82"
	setupAddress.Prompt = ""
	setupAddress.CharLimit = 120
	setupAddress.Width = 36

	setupTailscale := textinput.New()
	setupTailscale.Placeholder = "optional, e.g. 100.101.102.103"
	setupTailscale.Prompt = ""
	setupTailscale.CharLimit = 120
	setupTailscale.Width = 36

	setupUser := textinput.New()
	setupUser.Placeholder = "e.g. asuna"
	setupUser.Prompt = ""
	setupUser.CharLimit = 80
	setupUser.Width = 36

	setupRemoteDir := textinput.New()
	setupRemoteDir.Placeholder = "~/docker"
	setupRemoteDir.Prompt = ""
	setupRemoteDir.CharLimit = 160
	setupRemoteDir.Width = 36

	model := Model{
		cfg:       cfg,
		manager:   manager,
		activeTab: tabOverview,
		loading:   len(cfg.Hosts) > 0,
		status:    "Refreshing container inventory across all hosts...",
		deploy: deployForm{
			project:     project,
			composePath: composePath,
			envPath:     envPath,
		},
		setup: setupForm{
			active:    len(cfg.Hosts) == 0,
			name:      setupName,
			address:   setupAddress,
			tailscale: setupTailscale,
			user:      setupUser,
			remoteDir: setupRemoteDir,
		},
	}
	model.focusDeployField(1)
	model.focusSetupField(0)
	model.setup.remoteDir.SetValue(cfg.RemoteAppDir)
	if model.setup.active {
		model.status = "Add your first remote host to begin"
	}
	return model
}

func (m Model) Init() tea.Cmd {
	if m.setup.active {
		return nil
	}
	return tea.Batch(
		startRefreshCmd(m.manager, m.showAll),
		pollCmd(m.cfg.RefreshInterval.Duration),
	)
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case refreshLoadedMsg:
		m.loading = false
		m.refreshCh = nil
		m.containers = msg.containers
		m.snapshots = msg.snapshots
		m.lastRefresh = msg.at
		m.status = refreshSummary(msg.containers, msg.snapshots)
		m.clampSelection()
		return m, nil

	case refreshProgressMsg:
		if m.loading {
			m.status = msg.status
			if m.refreshCh != nil {
				return m, waitForRefreshEventCmd(m.refreshCh)
			}
		}
		return m, nil

	case refreshStartedMsg:
		m.loading = true
		m.refreshCh = msg.stream
		m.status = "Refreshing host inventory..."
		return m, tea.Batch(
			waitForRefreshEventCmd(m.refreshCh),
			spinnerCmd(),
		)

	case actionDoneMsg:
		if msg.err != nil {
			m.status = fmt.Sprintf("%s failed for %s: %v", strings.Title(msg.action), msg.target, msg.err)
		} else {
			m.status = fmt.Sprintf("%s sent to %s", strings.Title(msg.action), msg.target)
		}
		m.loading = true
		return m, startRefreshCmd(m.manager, m.showAll)

	case deployDoneMsg:
		m.deploy.deploying = false
		if msg.err != nil {
			m.status = fmt.Sprintf("Deploy failed on %s: %v", msg.host, msg.err)
			return m, nil
		}
		m.status = fmt.Sprintf("Deployed %s to %s", msg.project, msg.host)
		m.loading = true
		return m, startRefreshCmd(m.manager, m.showAll)

	case setupTestDoneMsg:
		m.setup.testing = false
		if msg.err != nil {
			m.setup.testStatus = "Connection test failed: " + msg.err.Error()
			m.status = "Connection test failed"
			return m, nil
		}
		m.setup.testStatus = msg.summary
		m.status = "Connection test succeeded"
		return m, nil

	case setupSaveDoneMsg:
		m.setup.saving = false
		if msg.err != nil {
			m.status = "Save failed: " + msg.err.Error()
			return m, nil
		}
		m.setup.active = false
		m.activeTab = tabOverview
		m.loading = true
		m.status = fmt.Sprintf("Saved %d hosts to %s", len(m.cfg.Hosts), m.cfg.ConfigPath)
		return m, tea.Batch(
			startRefreshCmd(m.manager, m.showAll),
			pollCmd(m.cfg.RefreshInterval.Duration),
		)

	case pollMsg:
		if m.loading || m.deploy.deploying || m.confirm != nil || m.logs.active {
			return m, pollCmd(m.cfg.RefreshInterval.Duration)
		}
		if m.activeTab == tabOverview {
			m.loading = true
			return m, tea.Batch(
				startRefreshCmd(m.manager, m.showAll),
				pollCmd(m.cfg.RefreshInterval.Duration),
			)
		}
		return m, pollCmd(m.cfg.RefreshInterval.Duration)

	case spinnerTickMsg:
		if !m.isBusy() {
			return m, nil
		}
		m.spinner = (m.spinner + 1) % len(spinnerFrames)
		return m, spinnerCmd()

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" || msg.String() == "q" {
			m.stopLogs()
			return m, tea.Quit
		}
		if m.setup.active {
			return m.handleSetup(msg)
		}
		if m.logs.active {
			return m.handleLogs(msg)
		}
		if m.confirm != nil {
			return m.handleConfirm(msg)
		}
		switch msg.String() {
		case "1", "[":
			m.activeTab = tabOverview
			m.status = tabStatus(m.activeTab)
			return m, nil
		case "2", "]":
			m.activeTab = (m.activeTab + 1) % 2
			m.status = tabStatus(m.activeTab)
			return m, nil
		}
		if m.activeTab == tabOverview {
			return m.handleOverview(msg)
		}
		return m.handleDeploy(msg)

	case logLineMsg:
		if !m.logs.active {
			return m, nil
		}
		if msg.err != nil {
			m.logs.err = msg.err.Error()
			m.status = "Log stream ended with an error"
			return m, nil
		}
		if msg.done {
			m.status = "Log stream ended"
			return m, nil
		}
		m.logs.lines = append(m.logs.lines, msg.line)
		if len(m.logs.lines) > 1000 {
			m.logs.lines = m.logs.lines[len(m.logs.lines)-1000:]
		}
		return m, waitForLogLineCmd(m.logs.stream)
	}

	return m, nil
}

func (m Model) View() string {
	if m.width == 0 || m.height == 0 {
		return "Loading Shipyard..."
	}

	header := m.renderHeader()
	tabs := m.renderTabs()
	footer := m.renderFooter()
	bodyHeight := max(8, m.height-lipgloss.Height(header)-lipgloss.Height(tabs)-lipgloss.Height(footer))

	var body string
	if m.setup.active {
		body = m.renderSetup(bodyHeight)
	} else if m.logs.active {
		body = m.renderLogs(bodyHeight)
	} else if m.activeTab == tabOverview {
		body = m.renderOverview(bodyHeight)
	} else {
		body = m.renderDeploy(bodyHeight)
	}

	view := lipgloss.JoinVertical(lipgloss.Left, header, tabs, body, footer)
	if m.confirm != nil {
		view = overlayCenter(view, m.width, m.height, m.renderConfirm())
	}
	return appStyle.Width(m.width).Render(view)
}

func (m Model) handleOverview(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	visible := m.filteredContainers()

	switch msg.String() {
	case "r":
		m.loading = true
		m.status = "Refreshing host inventory..."
		return m, startRefreshCmd(m.manager, m.showAll)
	case "down", "j":
		if m.cursor < len(visible)-1 {
			m.cursor++
		}
		m.ensureScroll()
		return m, nil
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
		m.ensureScroll()
		return m, nil
	case "left", "h":
		m.changeFilter(-1)
		return m, nil
	case "right", "l":
		m.changeFilter(1)
		return m, nil
	case "a":
		m.showAll = !m.showAll
		m.loading = true
		if m.showAll {
			m.status = "Showing all containers, including stopped ones"
		} else {
			m.status = "Showing running containers only"
		}
		return m, startRefreshCmd(m.manager, m.showAll)
	case "s":
		container, ok := m.selectedContainer()
		if !ok {
			return m, nil
		}
		m.confirm = &confirmAction{action: "start", container: container}
		return m, nil
	case "x":
		container, ok := m.selectedContainer()
		if !ok {
			return m, nil
		}
		m.confirm = &confirmAction{action: "stop", container: container}
		return m, nil
	case "R":
		container, ok := m.selectedContainer()
		if !ok {
			return m, nil
		}
		m.confirm = &confirmAction{action: "restart", container: container}
		return m, nil
	case "enter":
		container, ok := m.selectedContainer()
		if !ok {
			return m, nil
		}
		return m.startLogs(container)
	}

	return m, nil
}

func (m Model) handleDeploy(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "r":
		m.loading = true
		m.status = "Refreshing host inventory..."
		return m, startRefreshCmd(m.manager, m.showAll)
	case "shift+tab", "up":
		m.focusDeployField((m.deploy.focus + 4) % 5)
		return m, nil
	case "tab", "down":
		m.focusDeployField((m.deploy.focus + 1) % 5)
		return m, nil
	case "left", "h":
		if m.deploy.focus == 0 {
			m.deploy.hostIndex = clampIndex(m.deploy.hostIndex-1, len(m.manager.Hosts()))
			return m, nil
		}
	case "right", "l":
		if m.deploy.focus == 0 {
			m.deploy.hostIndex = clampIndex(m.deploy.hostIndex+1, len(m.manager.Hosts()))
			return m, nil
		}
	case "enter":
		if m.deploy.focus == 4 {
			return m.startDeploy()
		}
		m.focusDeployField((m.deploy.focus + 1) % 5)
		return m, nil
	case "ctrl+s", "d":
		return m.startDeploy()
	}

	var cmd tea.Cmd
	switch m.deploy.focus {
	case 1:
		m.deploy.project, cmd = m.deploy.project.Update(msg)
	case 2:
		m.deploy.composePath, cmd = m.deploy.composePath.Update(msg)
	case 3:
		m.deploy.envPath, cmd = m.deploy.envPath.Update(msg)
	}
	return m, cmd
}

func (m Model) handleSetup(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "shift+tab", "up":
		m.focusSetupField((m.setup.focus + 7) % 8)
		return m, nil
	case "tab", "down":
		m.focusSetupField((m.setup.focus + 1) % 8)
		return m, nil
	case "enter":
		switch m.setup.focus {
		case 5:
			return m.startSetupTest()
		case 6:
			return m.addSetupHost()
		case 7:
			return m.saveSetup()
		default:
			m.focusSetupField((m.setup.focus + 1) % 8)
			return m, nil
		}
	}

	var cmd tea.Cmd
	switch m.setup.focus {
	case 0:
		m.setup.name, cmd = m.setup.name.Update(msg)
	case 1:
		m.setup.address, cmd = m.setup.address.Update(msg)
	case 2:
		m.setup.tailscale, cmd = m.setup.tailscale.Update(msg)
	case 3:
		m.setup.user, cmd = m.setup.user.Update(msg)
	case 4:
		m.setup.remoteDir, cmd = m.setup.remoteDir.Update(msg)
	}
	return m, cmd
}

func (m Model) handleConfirm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "n":
		m.status = "Action cancelled"
		m.confirm = nil
		return m, nil
	case "y", "enter":
		confirm := *m.confirm
		m.confirm = nil
		m.loading = true
		m.status = fmt.Sprintf("Sending %s to %s...", confirm.action, confirm.container.Name)
		return m, actionCmd(m.manager, confirm)
	}
	return m, nil
}

func (m Model) handleLogs(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "b":
		m.stopLogs()
		m.status = "Returned to overview"
		return m, nil
	}
	return m, nil
}

func (m Model) startDeploy() (tea.Model, tea.Cmd) {
	if m.deploy.deploying {
		return m, nil
	}
	req := docker.DeployRequest{
		Host:        m.deployHost(),
		ProjectName: strings.TrimSpace(m.deploy.project.Value()),
		ComposePath: strings.TrimSpace(m.deploy.composePath.Value()),
		EnvPath:     strings.TrimSpace(m.deploy.envPath.Value()),
	}
	if req.ProjectName == "" || req.ComposePath == "" {
		m.status = "Project name and compose path are required"
		return m, nil
	}
	if !filepath.IsAbs(req.ComposePath) {
		m.status = "Compose path must be absolute"
		return m, nil
	}
	if req.EnvPath != "" && !filepath.IsAbs(req.EnvPath) {
		m.status = ".env path must be absolute"
		return m, nil
	}
	m.deploy.deploying = true
	m.status = fmt.Sprintf("Deploying %s to %s...", req.ProjectName, req.Host)
	return m, tea.Batch(
		deployCmd(m.manager, req),
		spinnerCmd(),
	)
}

func (m *Model) focusDeployField(index int) {
	m.deploy.focus = index
	inputs := []*textinput.Model{
		nil,
		&m.deploy.project,
		&m.deploy.composePath,
		&m.deploy.envPath,
	}
	for idx, input := range inputs {
		if idx == 0 || input == nil {
			continue
		}
		if idx == index {
			input.Focus()
			continue
		}
		input.Blur()
	}
}

func (m *Model) focusSetupField(index int) {
	m.setup.focus = index
	inputs := []*textinput.Model{
		&m.setup.name,
		&m.setup.address,
		&m.setup.tailscale,
		&m.setup.user,
		&m.setup.remoteDir,
	}
	for idx, input := range inputs {
		if idx == index {
			input.Focus()
			continue
		}
		input.Blur()
	}
}

func (m *Model) changeFilter(delta int) {
	hostCount := len(m.manager.Hosts()) + 1
	m.filterIndex = clampIndex(m.filterIndex+delta, hostCount)
	m.cursor = 0
	m.scroll = 0
	if m.filterIndex == 0 {
		m.status = "Showing all hosts"
		return
	}
	m.status = fmt.Sprintf("Filtered to %s", m.manager.Hosts()[m.filterIndex-1].DisplayName())
}

func (m *Model) clampSelection() {
	visible := m.filteredContainers()
	if len(visible) == 0 {
		m.cursor = 0
		m.scroll = 0
		return
	}
	if m.cursor >= len(visible) {
		m.cursor = len(visible) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	m.ensureScroll()
}

func (m *Model) ensureScroll() {
	visibleRows := m.overviewVisibleRows()
	if m.cursor < m.scroll {
		m.scroll = m.cursor
	}
	if m.cursor >= m.scroll+visibleRows {
		m.scroll = m.cursor - visibleRows + 1
	}
	if m.scroll < 0 {
		m.scroll = 0
	}
}

func (m Model) filteredContainers() []docker.Container {
	if m.filterIndex == 0 {
		return m.containers
	}
	hostName := m.manager.Hosts()[m.filterIndex-1].DisplayName()
	filtered := make([]docker.Container, 0)
	for _, container := range m.containers {
		if container.Host == hostName {
			filtered = append(filtered, container)
		}
	}
	return filtered
}

func (m Model) selectedContainer() (docker.Container, bool) {
	visible := m.filteredContainers()
	if len(visible) == 0 || m.cursor >= len(visible) {
		return docker.Container{}, false
	}
	return visible[m.cursor], true
}

func (m Model) renderHeader() string {
	if m.setup.active {
		return titleStyle.Width(m.width).Render(" Shipyard - First Run Setup ") +
			"\n" + headerStyle.Render("  Add your remote Docker hosts before entering the main view")
	}
	mode := "running only"
	if m.showAll {
		mode = "all containers"
	}
	meta := fmt.Sprintf("Hosts %d • View %s", len(m.manager.Hosts()), mode)
	if !m.lastRefresh.IsZero() {
		meta += " • Last refresh " + m.lastRefresh.Format("15:04:05")
	}
	return titleStyle.Width(m.width).Render(" Shipyard - Remote Docker Fleet Control ") +
		"\n" + headerStyle.Render("  "+meta)
}

func (m Model) renderTabs() string {
	if m.setup.active {
		return "  " + selectedStyle.Render("Setup") + "\n"
	}
	overview := valueStyle.Render("Overview")
	deploy := valueStyle.Render("Deploy")
	logs := valueStyle.Render("Logs")
	if m.logs.active {
		logs = selectedStyle.Render("Logs")
	} else if m.activeTab == tabOverview {
		overview = selectedStyle.Render("Overview")
	} else {
		deploy = selectedStyle.Render("Deploy")
	}
	return "  " + overview + "  " + deploy + "  " + logs + "\n"
}

func (m Model) renderSetup(bodyHeight int) string {
	var b strings.Builder
	b.WriteString("  Add Remote Hosts:\n\n")
	b.WriteString(m.renderSetupInputField(0, "Host Name", m.setup.name.View()))
	b.WriteString("\n")
	b.WriteString(m.renderSetupInputField(1, "SSH Address", m.setup.address.View()))
	b.WriteString("\n")
	b.WriteString(m.renderSetupInputField(2, "Tailscale Address", displayInputValue(m.setup.tailscale, "<optional>")))
	b.WriteString("\n")
	b.WriteString(m.renderSetupInputField(3, "SSH User", m.setup.user.View()))
	b.WriteString("\n\n")
	b.WriteString(m.renderSetupInputField(4, "Deploy Path", m.setup.remoteDir.View()))
	b.WriteString("\n\n")
	b.WriteString(m.renderSetupAction(5, "Test Connection", m.setup.testing))
	b.WriteString("\n")
	b.WriteString(m.renderSetupAction(6, "Add Host", false))
	b.WriteString("\n")
	b.WriteString(m.renderSetupAction(7, "Save And Continue", m.setup.saving))
	b.WriteString("\n\n")

	if m.setup.testStatus != "" {
		b.WriteString("  ")
		b.WriteString(labelStyle.Render("Last Test: "))
		if strings.HasPrefix(m.setup.testStatus, "Connection test failed:") {
			b.WriteString(errorStyle(m.setup.testStatus))
		} else {
			b.WriteString(valueStyle.Render(m.setup.testStatus))
		}
		b.WriteString("\n\n")
	}

	b.WriteString("  ")
	b.WriteString(labelStyle.Render("Configured Hosts:"))
	b.WriteString("\n")
	if len(m.cfg.Hosts) == 0 {
		b.WriteString("  ")
		b.WriteString(subtitleStyle.Render("No hosts added yet. Add at least one host, then save."))
		b.WriteString("\n")
	} else {
		for _, host := range m.cfg.Hosts {
			b.WriteString("  ")
			b.WriteString(valueStyle.Render("- " + host.DisplayName()))
			b.WriteString(" ")
			b.WriteString(labelStyle.Render("(" + host.User + "@" + host.Address + ")"))
			if host.HasTailscaleAddress() {
				b.WriteString(" ")
				b.WriteString(labelStyle.Render("ts=" + host.TailscaleAddress))
			}
			b.WriteString(" ")
			b.WriteString(valueStyle.Render(host.RemoteAppDir))
			b.WriteString("\n")
		}
	}

	b.WriteString("\n")
	b.WriteString(helpStyle.Render("  Use tab or ↑/↓ to move, Enter to activate, q to quit"))
	return b.String()
}

func (m Model) renderOverview(bodyHeight int) string {
	visible := m.filteredContainers()
	rowBudget := max(4, bodyHeight-15)
	start := min(m.scroll, max(0, len(visible)-1))
	end := min(len(visible), start+rowBudget)

	var b strings.Builder
	b.WriteString("  ")
	b.WriteString(labelStyle.Render("Host Filter: "))
	b.WriteString(m.renderHostFilterText())
	b.WriteString("\n\n")
	b.WriteString("  Select Container:\n\n")

	if len(visible) == 0 {
		b.WriteString("  ")
		b.WriteString(subtitleStyle.Render("No containers match the current host filter."))
	} else {
		for idx := start; idx < end; idx++ {
			container := visible[idx]
			cursor := "  "
			style := valueStyle
			if idx == m.cursor {
				cursor = "> "
				style = selectedStyle
			}

			b.WriteString("  ")
			b.WriteString(cursor)
			b.WriteString(style.Render(container.Name))
			b.WriteString(" ")
			b.WriteString(labelStyle.Render("(" + container.Host + ")"))
			b.WriteString(" ")
			b.WriteString(valueStyle.Render(container.Status))
			b.WriteString("\n")
		}
	}

	if end < len(visible) {
		b.WriteString("\n  ")
		b.WriteString(subtitleStyle.Render(fmt.Sprintf("%d more containers below", len(visible)-end)))
	}

	b.WriteString("\n")
	if container, ok := m.selectedContainer(); ok {
		b.WriteString("  ")
		b.WriteString(labelStyle.Render("Selected: "))
		b.WriteString(valueStyle.Render(container.Name))
		b.WriteString(" ")
		b.WriteString(labelStyle.Render("(" + container.Host + ")"))
		b.WriteString("\n\n")
		b.WriteString("  ")
		b.WriteString(labelStyle.Render("Status: "))
		b.WriteString(valueStyle.Render(container.Status))
		b.WriteString("\n")
		b.WriteString("  ")
		b.WriteString(labelStyle.Render("Image: "))
		b.WriteString(valueStyle.Render(container.Image))
		b.WriteString("\n")
		b.WriteString("  ")
		b.WriteString(labelStyle.Render("Ports: "))
		b.WriteString(valueStyle.Render(firstNonBlank(container.Ports, "none")))
		b.WriteString("\n")
	}

	b.WriteString("\n  ")
	b.WriteString(labelStyle.Render("Host Health:"))
	b.WriteString("\n")
	for _, snapshot := range m.snapshots {
		b.WriteString("  ")
		b.WriteString(valueStyle.Render(snapshot.Host))
		b.WriteString(": ")
		if snapshot.Err != nil {
			b.WriteString(errorStyle(hostHealthLabel(snapshot)))
		} else {
			b.WriteString(valueStyle.Render(fmt.Sprintf("%d containers", len(snapshot.Containers))))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(helpStyle.Render("  Use ↑/↓ to select, Enter for logs, h/l to filter, s/x/R to control, a to toggle all, 2 for deploy, q to quit"))

	return b.String()
}

func (m Model) renderLogs(bodyHeight int) string {
	var b strings.Builder
	b.WriteString("  Live Container Logs:\n\n")
	b.WriteString("  ")
	b.WriteString(labelStyle.Render("Container: "))
	b.WriteString(selectedStyle.Render(m.logs.container.Name))
	b.WriteString(" ")
	b.WriteString(labelStyle.Render("(" + m.logs.container.Host + ")"))
	b.WriteString("\n")
	b.WriteString("  ")
	b.WriteString(labelStyle.Render("Status: "))
	b.WriteString(valueStyle.Render(m.logs.container.Status))
	b.WriteString("\n\n")

	visibleLines := max(8, bodyHeight-10)
	start := 0
	if len(m.logs.lines) > visibleLines {
		start = len(m.logs.lines) - visibleLines
	}
	for _, line := range m.logs.lines[start:] {
		b.WriteString("  ")
		b.WriteString(valueStyle.Render(line))
		b.WriteString("\n")
	}
	if len(m.logs.lines) == 0 {
		b.WriteString("  Waiting for log output...\n")
	}
	if m.logs.err != "" {
		b.WriteString("\n  ")
		b.WriteString(errorStyle(m.logs.err))
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(helpStyle.Render("  Live follow mode. Press esc or b to return, q to quit"))
	return b.String()
}

func (m Model) renderDeploy(bodyHeight int) string {
	var b strings.Builder
	b.WriteString("  Deploy Bundle:\n\n")
	b.WriteString(m.renderDeployField(0, "Target Host", m.deployHost()))
	b.WriteString("\n")
	b.WriteString(m.renderDeployField(1, "Project Name", displayInputValue(m.deploy.project, "<required>")))
	b.WriteString("\n")
	b.WriteString(m.renderDeployField(2, "Compose File", displayInputValue(m.deploy.composePath, "<required absolute path>")))
	b.WriteString("\n")
	b.WriteString(m.renderDeployField(3, "Env File", displayInputValue(m.deploy.envPath, "<optional absolute path>")))
	b.WriteString("\n")
	buttonLabel := "Deploy Bundle"
	if m.deploy.deploying {
		buttonLabel = "Deploying..."
	}
	b.WriteString(m.renderDeployField(4, "Action", buttonLabel))
	b.WriteString("\n\n")
	b.WriteString("  ")
	b.WriteString(labelStyle.Render("Remote path: "))
	b.WriteString(valueStyle.Render(m.manager.Hosts()[m.deploy.hostIndex].RemoteAppDir))
	b.WriteString("\n")
	b.WriteString("  ")
	b.WriteString(labelStyle.Render("Compose command: "))
	b.WriteString(valueStyle.Render(m.manager.Hosts()[m.deploy.hostIndex].ComposeCommand))
	b.WriteString("\n")

	host := m.deployHost()
	for _, snapshot := range m.snapshots {
		if snapshot.Host != host {
			continue
		}
		b.WriteString("\n  ")
		b.WriteString(labelStyle.Render("Selected Host: "))
		b.WriteString(valueStyle.Render(snapshot.Host))
		b.WriteString("\n")
		if snapshot.Err != nil {
			b.WriteString("  ")
			b.WriteString(errorStyle(hostHealthLabel(snapshot)))
			b.WriteString("\n")
		} else {
			b.WriteString("  ")
			b.WriteString(labelStyle.Render("Reachability: "))
			b.WriteString(valueStyle.Render("ok"))
			b.WriteString("\n")
			b.WriteString("  ")
			b.WriteString(labelStyle.Render("Containers: "))
			b.WriteString(valueStyle.Render(fmt.Sprintf("%d", len(snapshot.Containers))))
			b.WriteString("\n")
		}
	}

	b.WriteString("\n")
	b.WriteString(helpStyle.Render("  Use ↑/↓ or tab to move, h/l to change host, Enter to advance, ctrl+s to deploy, 1 for overview, q to quit"))
	return b.String()
}

func (m Model) renderFooter() string {
	status := m.status
	if status == "" {
		status = "Ready"
	}
	if m.isBusy() {
		status = spinnerFrames[m.spinner%len(spinnerFrames)] + " " + status
	}
	return "\n" + helpStyle.Render("  "+status)
}

func (m Model) renderConfirm() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render(" Confirm Container Action "))
	b.WriteString("\n\n")
	b.WriteString("  ")
	b.WriteString(valueStyle.Render(strings.Title(m.confirm.action)))
	b.WriteString(" ")
	b.WriteString(selectedStyle.Render(m.confirm.container.Name))
	b.WriteString(" ")
	b.WriteString(labelStyle.Render("(" + m.confirm.container.Host + ")"))
	b.WriteString("\n\n")
	b.WriteString(helpStyle.Render("  Press y to confirm, n to cancel"))
	return b.String()
}

func (m Model) overviewVisibleRows() int {
	return max(4, m.height-16)
}

func (m *Model) stopLogs() {
	if m.logs.cancel != nil {
		m.logs.cancel()
	}
	m.logs = logView{}
}

func (m Model) deployHost() string {
	hosts := m.manager.Hosts()
	if len(hosts) == 0 {
		return ""
	}
	if m.deploy.hostIndex >= len(hosts) {
		m.deploy.hostIndex = 0
	}
	return hosts[m.deploy.hostIndex].DisplayName()
}

func (m Model) startSetupTest() (tea.Model, tea.Cmd) {
	host, err := m.currentSetupHost()
	if err != nil {
		m.setup.testStatus = ""
		m.status = err.Error()
		return m, nil
	}
	m.setup.testing = true
	m.setup.testStatus = ""
	m.status = fmt.Sprintf("Testing connection to %s...", host.DisplayName())
	return m, tea.Batch(
		setupTestCmd(m.manager, host),
		spinnerCmd(),
	)
}

func (m Model) addSetupHost() (tea.Model, tea.Cmd) {
	host, err := m.currentSetupHost()
	if err != nil {
		m.status = err.Error()
		return m, nil
	}
	upsertHost(m.cfg, host)
	m.status = fmt.Sprintf("Added %s", host.DisplayName())
	m.setup.name.SetValue("")
	m.setup.address.SetValue("")
	m.setup.tailscale.SetValue("")
	m.setup.user.SetValue("")
	m.setup.testStatus = ""
	m.focusSetupField(0)
	return m, nil
}

func (m Model) saveSetup() (tea.Model, tea.Cmd) {
	if len(m.cfg.Hosts) == 0 {
		m.status = "Add at least one host before saving"
		return m, nil
	}
	m.setup.saving = true
	m.status = "Saving config..."
	return m, tea.Batch(
		setupSaveCmd(m.cfg),
		spinnerCmd(),
	)
}

func startRefreshCmd(manager *docker.Manager, showAll bool) tea.Cmd {
	return func() tea.Msg {
		stream := make(chan tea.Msg, 64)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			containers, snapshots := manager.RefreshWithProgress(ctx, showAll, func(status string) {
				select {
				case stream <- refreshProgressMsg{status: status}:
				default:
				}
			})
			stream <- refreshLoadedMsg{
				containers: containers,
				snapshots:  snapshots,
				at:         time.Now(),
			}
			close(stream)
		}()
		return refreshStartedMsg{stream: stream}
	}
}

func setupTestCmd(manager *docker.Manager, host config.Host) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		summary, err := manager.TestHost(ctx, host)
		return setupTestDoneMsg{summary: summary, err: err}
	}
}

func setupSaveCmd(cfg *config.Config) tea.Cmd {
	return func() tea.Msg {
		return setupSaveDoneMsg{err: cfg.Save()}
	}
}

func waitForRefreshEventCmd(stream <-chan tea.Msg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-stream
		if !ok {
			return nil
		}
		return msg
	}
}

func waitForLogLineCmd(stream <-chan docker.LogMessage) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-stream
		if !ok {
			return logLineMsg{done: true}
		}
		return logLineMsg{
			line: msg.Line,
			err:  msg.Err,
			done: msg.Done,
		}
	}
}

func actionCmd(manager *docker.Manager, confirm confirmAction) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err := manager.ContainerAction(ctx, confirm.container.Host, confirm.container.ID, confirm.action)
		return actionDoneMsg{
			action: confirm.action,
			target: confirm.container.Name,
			err:    err,
		}
	}
}

func deployCmd(manager *docker.Manager, req docker.DeployRequest) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		err := manager.Deploy(ctx, req)
		return deployDoneMsg{
			host:    req.Host,
			project: req.ProjectName,
			err:     err,
		}
	}
}

func pollCmd(interval time.Duration) tea.Cmd {
	return tea.Tick(interval, func(t time.Time) tea.Msg {
		return pollMsg(t)
	})
}

func spinnerCmd() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(t time.Time) tea.Msg {
		return spinnerTickMsg(t)
	})
}

func overlayCenter(base string, width, height int, overlay string) string {
	overlayWidth := lipgloss.Width(overlay)
	left := max(0, (width-overlayWidth)/2)
	padTop := max(1, height-lipgloss.Height(base)-lipgloss.Height(overlay)-2)
	return base + "\n" + strings.Repeat("\n", padTop) + lipgloss.NewStyle().MarginLeft(left).Render(overlay)
}

func clampIndex(value, size int) int {
	if size <= 0 {
		return 0
	}
	if value < 0 {
		return size - 1
	}
	if value >= size {
		return 0
	}
	return value
}

func tabStatus(active tab) string {
	if active == tabOverview {
		return "Overview: aggregated containers across every host"
	}
	return "Deploy: upload docker-compose.yml and .env to a chosen host"
}

func firstNonBlank(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func (m Model) isBusy() bool {
	return m.loading || m.deploy.deploying || m.setup.testing || m.setup.saving
}

func hostHealthLabel(snapshot docker.HostSnapshot) string {
	if snapshot.Err != nil {
		return "unreachable"
	}
	return "ok"
}

var spinnerFrames = []string{"|", "/", "-", "\\"}

func (m Model) selectionLabel() string {
	visible := m.filteredContainers()
	if len(visible) == 0 {
		return "no selection"
	}
	if m.cursor < 0 || m.cursor >= len(visible) {
		return "no selection"
	}
	container := visible[m.cursor]
	return fmt.Sprintf("%d/%d %s@%s", m.cursor+1, len(visible), container.Name, container.Host)
}

func (m Model) renderHostFilterText() string {
	parts := make([]string, 0, len(m.manager.Hosts())+1)
	if m.filterIndex == 0 {
		parts = append(parts, selectedStyle.Render("all"))
	} else {
		parts = append(parts, valueStyle.Render("all"))
	}
	for idx, host := range m.manager.Hosts() {
		if m.filterIndex == idx+1 {
			parts = append(parts, selectedStyle.Render(host.DisplayName()))
			continue
		}
		parts = append(parts, valueStyle.Render(host.DisplayName()))
	}
	return strings.Join(parts, "  ")
}

func (m Model) currentSetupHost() (config.Host, error) {
	name := strings.TrimSpace(m.setup.name.Value())
	address := strings.TrimSpace(m.setup.address.Value())
	tailscaleAddress := strings.TrimSpace(m.setup.tailscale.Value())
	user := strings.TrimSpace(m.setup.user.Value())
	remoteDir := strings.TrimSpace(m.setup.remoteDir.Value())

	if name == "" {
		return config.Host{}, fmt.Errorf("host name is required")
	}
	if address == "" {
		return config.Host{}, fmt.Errorf("SSH address is required")
	}
	if user == "" {
		return config.Host{}, fmt.Errorf("SSH user is required")
	}
	if remoteDir == "" {
		remoteDir = m.cfg.RemoteAppDir
	}

	return config.Host{
		Name:             name,
		Hostname:         name,
		Address:          address,
		TailscaleAddress: tailscaleAddress,
		User:             user,
		Port:             22,
		ComposeCommand:   "docker compose",
		RemoteAppDir:     remoteDir,
	}, nil
}

func upsertHost(cfg *config.Config, host config.Host) {
	for idx := range cfg.Hosts {
		current := cfg.Hosts[idx]
		if current.DisplayName() == host.DisplayName() || current.Address == host.Address {
			cfg.Hosts[idx] = host
			return
		}
	}
	cfg.Hosts = append(cfg.Hosts, host)
}

func (m Model) renderDeployField(index int, label, value string) string {
	cursor := "  "
	style := valueStyle
	if m.deploy.focus == index {
		cursor = "> "
		style = selectedStyle
	}
	return "  " + cursor + labelStyle.Render(label+": ") + style.Render(value)
}

func (m Model) renderSetupInputField(index int, label, value string) string {
	cursor := "  "
	if m.setup.focus == index {
		cursor = "> "
	}
	return "  " + cursor + labelStyle.Render(label+": ") + value
}

func (m Model) renderSetupAction(index int, label string, busy bool) string {
	cursor := "  "
	style := valueStyle
	if m.setup.focus == index {
		cursor = "> "
		style = selectedStyle
	}
	if busy {
		label += "..."
	}
	return "  " + cursor + style.Render(label)
}

func (m Model) startLogs(container docker.Container) (tea.Model, tea.Cmd) {
	m.stopLogs()
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := m.manager.StreamLogs(ctx, container.Host, container.ID, 200)
	if err != nil {
		cancel()
		m.status = fmt.Sprintf("Failed to open logs for %s: %v", container.Name, err)
		return m, nil
	}
	m.logs = logView{
		active:    true,
		container: container,
		lines: []string{
			fmt.Sprintf("Streaming logs from %s on %s...", container.Name, container.Host),
		},
		cancel: cancel,
		stream: stream,
	}
	m.status = fmt.Sprintf("Viewing logs for %s", container.Name)
	return m, waitForLogLineCmd(stream)
}

func displayInputValue(input textinput.Model, fallback string) string {
	value := strings.TrimSpace(input.Value())
	if value == "" {
		return fallback
	}
	return value
}

func errorStyle(text string) string {
	return lipgloss.NewStyle().Foreground(errorColor).Bold(true).Render(text)
}

func refreshSummary(containers []docker.Container, snapshots []docker.HostSnapshot) string {
	errorCount := 0
	for _, snapshot := range snapshots {
		if snapshot.Err != nil {
			errorCount++
		}
	}
	if errorCount > 0 {
		return fmt.Sprintf("Loaded %d containers; %d of %d hosts reported errors", len(containers), errorCount, len(snapshots))
	}
	return fmt.Sprintf("Loaded %d containers from %d hosts", len(containers), len(snapshots))
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
