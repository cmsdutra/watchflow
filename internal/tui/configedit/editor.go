package configedit

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/watchflow/watchflow/internal/config"
)

// CloseMsg avisa a TUI de monitoramento que o usuário saiu do modo
// Configuração (Esc), quando ele foi aberto a partir dela.
type CloseMsg struct{}

type focusArea int

const (
	focusNav focusArea = iota
	focusForm
)

// navWidth é a largura fixa da coluna de navegação.
const navWidth = 24

// Model é o estado do modo Configuração.
type Model struct {
	path string
	// standalone indica que o modo foi aberto por 'watchflow config edit':
	// Esc encerra o programa em vez de voltar ao monitoramento.
	standalone bool

	doc     *document
	fatal   error
	nav     []navItem
	navIdx  int
	rows    []row
	rowIdx  int
	focus   focusArea
	width   int
	height  int
	message string
}

// New abre o arquivo de configuração em path.
func New(path string, standalone bool) Model {
	m := Model{path: config.ExpandPath(path), standalone: standalone, width: 100, height: 30}
	return m.reload()
}

// reload relê o arquivo do disco, mantendo a seleção quando possível.
func (m Model) reload() Model {
	prev := ""
	if m.navIdx < len(m.nav) {
		prev = m.nav[m.navIdx].path.String()
	}

	doc, err := loadDocument(m.path)
	m.doc, m.fatal = doc, err
	m.nav, m.rows = nil, nil
	if err != nil {
		return m
	}

	m.nav = doc.navItems()
	m.navIdx = 0
	for i, it := range m.nav {
		if it.path.String() == prev {
			m.navIdx = i
		}
	}
	return m.selectItem(m.navIdx)
}

func (m Model) selectItem(i int) Model {
	if i < 0 || i >= len(m.nav) {
		return m
	}
	m.navIdx = i
	m.rows = m.doc.rows(m.nav[i])
	if m.rowIdx >= len(m.rows) {
		m.rowIdx = 0
	}
	return m
}

// Init satisfaz tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// Update processa teclas e redimensionamento.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.message = ""
	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit
	case "esc":
		if m.focus == focusForm {
			m.focus = focusNav
			return m, nil
		}
		if m.standalone {
			return m, tea.Quit
		}
		return m, func() tea.Msg { return CloseMsg{} }
	case "r":
		m = m.reload()
		if m.fatal == nil {
			m.message = "arquivo relido do disco"
		}
		return m, nil
	}

	if m.fatal != nil {
		return m, nil
	}

	switch msg.String() {
	case "tab", "shift+tab":
		if m.focus == focusNav && len(m.rows) > 0 {
			m.focus = focusForm
		} else {
			m.focus = focusNav
		}
	case "enter", "right", "l":
		if m.focus == focusNav && len(m.rows) > 0 {
			m.focus = focusForm
		} else if m.focus == focusForm {
			m.message = "edição chega na próxima versão; por ora a tela é somente leitura"
		}
	case "left", "h":
		m.focus = focusNav
	case "up", "k":
		m = m.move(-1)
	case "down", "j":
		m = m.move(1)
	case "home", "g":
		m = m.move(-len(m.nav) - len(m.rows))
	case "end", "G":
		m = m.move(len(m.nav) + len(m.rows))
	}
	return m, nil
}

func (m Model) move(delta int) Model {
	if m.focus == focusForm {
		m.rowIdx = clamp(m.rowIdx+delta, 0, len(m.rows)-1)
		return m
	}
	m.rowIdx = 0
	return m.selectItem(clamp(m.navIdx+delta, 0, len(m.nav)-1))
}

func clamp(v, lo, hi int) int {
	if v > hi {
		v = hi
	}
	if v < lo {
		v = lo
	}
	return v
}

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("15"))
	headerStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	selectStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("15")).Background(lipgloss.Color("237"))
	okStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	warnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("11"))
	errorStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	borderStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
)

// View desenha o modo Configuração.
func (m Model) View() string {
	const title, mode = "WatchFlow · Configuração", "somente leitura"
	pathRoom := m.width - lipgloss.Width(title) - lipgloss.Width(mode) - 4
	header := titleStyle.Render(title) + "  " + dimStyle.Render(truncateLeft(m.path, pathRoom)) +
		"  " + dimStyle.Render(mode)

	if m.fatal != nil {
		return header + "\n\n" + errorStyle.Render("✗ "+m.fatal.Error()) + "\n\n" +
			dimStyle.Render("Corrija o arquivo e aperte r para reler · Esc sair")
	}

	footer := m.renderFooter()
	bodyHeight := m.height - 2 - lipgloss.Height(footer)
	if bodyHeight < 5 {
		bodyHeight = 5
	}

	nav := m.renderNav(bodyHeight)
	sep := borderStyle.Render(strings.TrimSuffix(strings.Repeat("│\n", bodyHeight), "\n"))
	form := m.renderForm(maxInt(m.width-navWidth-3, 20), bodyHeight)
	body := lipgloss.JoinHorizontal(lipgloss.Top, nav, sep+" ", form)

	return header + "\n" + body + "\n" + footer
}

func (m Model) renderNav(height int) string {
	lines := make([]string, 0, len(m.nav))
	for i, it := range m.nav {
		prefix := "▸ "
		if it.indent {
			prefix = "    "
		}
		label := prefix + it.label
		if m.doc.hasWarning(it.path) {
			label += " ⚠"
		}
		label = truncate(label, navWidth-1)
		switch {
		case i == m.navIdx && m.focus == focusNav:
			label = selectStyle.Render(pad(label, navWidth-1))
		case i == m.navIdx:
			label = headerStyle.Render(label)
		case !it.indent:
			label = titleStyle.Render(label)
		}
		lines = append(lines, label)
	}
	lines = window(lines, m.navIdx, height)
	return lipgloss.NewStyle().Width(navWidth).Render(strings.Join(lines, "\n"))
}

func (m Model) renderForm(width, height int) string {
	if len(m.nav) == 0 {
		return ""
	}
	it := m.nav[m.navIdx]
	lines := []string{headerStyle.Render(it.title()), ""}

	labelW := 0
	for _, r := range m.rows {
		labelW = maxInt(labelW, lipgloss.Width(r.label))
	}
	labelW = minInt(labelW, 22)

	formLines := make([]string, 0, len(m.rows))
	for i, r := range m.rows {
		marker := "  "
		if i == m.rowIdx && m.focus == focusForm {
			marker = "› "
		}
		badge := ""
		switch {
		case r.problem != "":
			badge = errorStyle.Render("✗")
		case r.badge != "" && r.badgeWarn:
			badge = warnStyle.Render(r.badge)
		case r.badge != "":
			badge = okStyle.Render(r.badge)
		}

		// Trunca o texto puro antes de aplicar estilo: cortar uma string já
		// estilizada partiria as sequências de escape ANSI.
		prefix := marker + pad(truncate(r.label, labelW), labelW) + "  "
		value := r.value
		if r.isDefault {
			value += " (padrão)"
		}
		value = truncate(value, width-lipgloss.Width(badge)-2-lipgloss.Width(prefix))
		if r.isDefault && !(i == m.rowIdx && m.focus == focusForm) {
			value = dimStyle.Render(value)
		}
		line := prefix + value
		if badge != "" {
			line = pad(line, width-lipgloss.Width(badge)-1) + " " + badge
		}
		if i == m.rowIdx && m.focus == focusForm {
			line = selectStyle.Render(line)
		}
		formLines = append(formLines, line)
	}

	// Reserva espaço para a ajuda do campo sob o cursor.
	help := m.currentHelp(width)
	avail := height - len(lines) - len(help) - 1
	formLines = window(formLines, m.rowIdx, maxInt(avail, 1))
	lines = append(lines, formLines...)
	if len(help) > 0 {
		lines = append(lines, "")
		lines = append(lines, help...)
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return strings.Join(lines, "\n")
}

// currentHelp devolve a ajuda e o problema da linha selecionada, quebrados na
// largura do formulário.
func (m Model) currentHelp(width int) []string {
	if len(m.rows) == 0 || m.focus != focusForm {
		return nil
	}
	r := m.rows[m.rowIdx]
	var out []string
	if r.problem != "" {
		for _, l := range wrap("✗ "+r.problem, width-2) {
			out = append(out, "  "+errorStyle.Render(l))
		}
	}
	for _, l := range wrap(r.help, width-2) {
		out = append(out, "  "+dimStyle.Render(l))
	}
	return out
}

func (m Model) renderFooter() string {
	var lines []string
	sep := borderStyle.Render(strings.Repeat("─", maxInt(m.width, 10)))
	lines = append(lines, sep)

	if m.doc.loadErr != nil {
		for _, l := range wrap("✗ "+m.doc.loadErr.Error(), m.width) {
			lines = append(lines, errorStyle.Render(l))
		}
	}

	var selected config.NodePath
	if len(m.nav) > 0 {
		selected = m.nav[m.navIdx].path
	}
	warnings := m.doc.sortedWarnings(selected)
	const maxWarnings = 3
	for i, w := range warnings {
		if i == maxWarnings {
			lines = append(lines, dimStyle.Render(fmt.Sprintf("  … e mais %d aviso(s); veja 'watchflow config validate --lint'", len(warnings)-maxWarnings)))
			break
		}
		for _, l := range wrap("⚠ "+w.text, m.width) {
			lines = append(lines, warnStyle.Render(l))
		}
	}
	if m.doc.loadErr == nil && len(warnings) == 0 {
		lines = append(lines, okStyle.Render("✓ configuração válida, sem avisos"))
	}

	keys := "Tab foco · ↑↓ navegar · r reler · Esc "
	if m.standalone {
		keys += "sair"
	} else {
		keys += "voltar ao monitoramento"
	}
	if m.message != "" {
		keys = m.message + "  ·  " + keys
	}
	lines = append(lines, dimStyle.Render(keys))
	return strings.Join(lines, "\n")
}

// window recorta lines para no máximo height linhas mantendo cursor visível.
func window(lines []string, cursor, height int) []string {
	if len(lines) <= height {
		return lines
	}
	start := clamp(cursor-height/2, 0, len(lines)-height)
	return lines[start : start+height]
}

func wrap(s string, width int) []string {
	if s == "" {
		return nil
	}
	if width < 10 {
		width = 10
	}
	var out []string
	var cur strings.Builder
	for _, word := range strings.Fields(s) {
		if cur.Len() > 0 && lipgloss.Width(cur.String())+1+lipgloss.Width(word) > width {
			out = append(out, cur.String())
			cur.Reset()
		}
		if cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		cur.WriteString(word)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func truncate(s string, max int) string {
	if max <= 1 {
		return ""
	}
	if lipgloss.Width(s) <= max {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && lipgloss.Width(string(r))+1 > max {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

func pad(s string, width int) string {
	if w := lipgloss.Width(s); w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return s
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// truncateLeft corta o começo de s, preservando o final (útil para caminhos,
// em que o nome do arquivo é a parte que interessa).
func truncateLeft(s string, max int) string {
	if max <= 1 {
		return ""
	}
	if lipgloss.Width(s) <= max {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && lipgloss.Width(string(r))+1 > max {
		r = r[1:]
	}
	return "…" + string(r)
}
