package configedit

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/watchflow/watchflow/internal/config"
)

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("15"))
	headerStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	selectStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("15")).Background(lipgloss.Color("237"))
	okStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	warnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("11"))
	errorStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	borderStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	addStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	delStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
)

// View desenha o modo Configuração.
func (m Model) View() string {
	header := m.renderHeader()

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
	formWidth := maxInt(m.width-navWidth-3, 20)

	var right string
	switch m.mode {
	case modeChecklist:
		right = m.renderChecklist(formWidth, bodyHeight)
	case modeConfirm:
		right = m.renderDialog("Confirmar", m.confirmText, "[s] sim   [n] não", formWidth, bodyHeight)
	case modeConflict:
		right = m.renderDialog("O arquivo mudou no disco",
			"Alguém alterou o config.yaml depois que ele foi aberto aqui. Salvar agora sobrescreveria essa mudança.",
			"[r] descartar o rascunho e reler   [o] sobrescrever mesmo assim   [n] voltar", formWidth, bodyHeight)
	case modeDiff:
		right = m.renderDiff(formWidth, bodyHeight)
	default:
		right = m.renderForm(formWidth, bodyHeight)
	}

	body := lipgloss.JoinHorizontal(lipgloss.Top, nav, sep+" ", right)
	return header + "\n" + body + "\n" + footer
}

func (m Model) renderHeader() string {
	const title = "WatchFlow · Configuração"
	state := ""
	if m.Dirty() {
		state = "● modificado"
	}
	pathRoom := m.width - lipgloss.Width(title) - lipgloss.Width(state) - 4
	out := titleStyle.Render(title) + "  " + dimStyle.Render(truncateLeft(m.path, pathRoom))
	if state != "" {
		out += "  " + warnStyle.Render(state)
	}
	return out
}

func (m Model) renderNav(height int) string {
	lines := make([]string, 0, len(m.nav))
	for i, it := range m.nav {
		prefix := "▸ "
		if it.indent {
			prefix = "    "
		}
		label := prefix + it.label
		if it.kind != itemNewWatcher && m.doc.hasWarning(it.path) {
			label += " ⚠"
		}
		label = truncate(label, navWidth-1)
		switch {
		case i == m.navIdx && m.focus == focusNav && m.mode == modeBrowse:
			label = selectStyle.Render(pad(label, navWidth-1))
		case i == m.navIdx:
			label = headerStyle.Render(label)
		case it.kind == itemNewWatcher:
			label = dimStyle.Render(label)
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
	if m.mode == modeInput && m.inputPurpose != inputField {
		return m.renderNewWatcher(width, height)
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
		selected := i == m.rowIdx && m.focus == focusForm
		editing := selected && m.mode == modeInput
		marker := "  "
		if selected {
			marker = "› "
		}
		prefix := marker + pad(truncate(r.label, labelW), labelW) + "  "

		if editing {
			m.input.Width = maxInt(width-lipgloss.Width(prefix)-2, 10)
			formLines = append(formLines, prefix+m.input.View())
			continue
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
		value := r.value
		if r.isDefault {
			value += " (padrão)"
		}
		value = truncate(value, width-lipgloss.Width(badge)-2-lipgloss.Width(prefix))
		if r.isDefault && !selected {
			value = dimStyle.Render(value)
		}
		line := prefix + value
		if badge != "" {
			line = pad(line, width-lipgloss.Width(badge)-1) + " " + badge
		}
		if selected {
			line = selectStyle.Render(line)
		}
		formLines = append(formLines, line)
	}

	help := m.currentHelp(width)
	avail := height - len(lines) - len(help) - 1
	formLines = window(formLines, m.rowIdx, maxInt(avail, 1))
	lines = append(lines, formLines...)
	if len(help) > 0 {
		lines = append(lines, "")
		lines = append(lines, help...)
	}
	return clip(lines, height)
}

// renderNewWatcher mostra as duas perguntas da criação de um watcher.
func (m Model) renderNewWatcher(width, height int) string {
	lines := []string{headerStyle.Render("Novo watcher"), ""}
	m.input.Width = maxInt(width-14, 10)
	if m.inputPurpose == inputNewWatcherName {
		lines = append(lines, "› Nome     "+m.input.View())
	} else {
		lines = append(lines, "  Nome     "+m.newName, "› Caminho  "+m.input.View())
	}
	lines = append(lines, "")
	if m.inputErr != "" {
		lines = append(lines, errorStyle.Render("  ✗ "+m.inputErr))
	}
	for _, l := range wrap("Os demais campos começam com os padrões (debounce 15s, max_wait 60s, pull_interval "+
		config.DefaultPullInterval+", ignore usual de cofres). ⏎ confirma · Esc cancela.", width-2) {
		lines = append(lines, "  "+dimStyle.Render(l))
	}
	return clip(lines, height)
}

// currentHelp devolve, para a linha selecionada, o erro da edição em curso,
// o problema do valor atual e a ajuda do campo.
func (m Model) currentHelp(width int) []string {
	if len(m.rows) == 0 || m.focus != focusForm {
		return nil
	}
	r := m.rows[m.rowIdx]
	var out []string
	if m.mode == modeInput && m.inputErr != "" {
		for _, l := range wrap("✗ "+m.inputErr, width-2) {
			out = append(out, "  "+errorStyle.Render(l))
		}
	} else if r.problem != "" {
		for _, l := range wrap("✗ "+r.problem, width-2) {
			out = append(out, "  "+errorStyle.Render(l))
		}
	}
	help := r.help
	if m.mode == modeInput && r.field != nil && !r.field.Required && r.field.Default != "" {
		help += " Vazio volta ao padrão (" + r.field.Default + ")."
	}
	for _, l := range wrap(help, width-2) {
		out = append(out, "  "+dimStyle.Render(l))
	}
	return out
}

func (m Model) renderChecklist(width, height int) string {
	lines := []string{headerStyle.Render("Pipelines de " + m.nav[m.navIdx].label), ""}
	for i, c := range m.checks {
		box := "[ ]"
		if c.on {
			box = "[x]"
		}
		line := "  " + box + " " + c.name
		if i == m.checkIdx {
			line = selectStyle.Render(pad("› "+box+" "+c.name, minInt(width, 40)))
		}
		lines = append(lines, line)
	}
	lines = append(lines, "")
	for _, l := range wrap("Espaço marca · ⏎ confirma · Esc cancela. Sem nenhum marcado, o watcher usa o pipeline Git embutido.", width-2) {
		lines = append(lines, "  "+dimStyle.Render(l))
	}
	return clip(lines, height)
}

func (m Model) renderDialog(title, text, keys string, width, height int) string {
	lines := []string{headerStyle.Render(title), ""}
	for _, l := range wrap(text, width-2) {
		lines = append(lines, "  "+l)
	}
	lines = append(lines, "")
	for _, l := range wrap(keys, width-2) {
		lines = append(lines, "  "+titleStyle.Render(l))
	}
	return clip(lines, height)
}

func (m Model) renderDiff(width, height int) string {
	n := countHunks(m.diff)
	lines := []string{headerStyle.Render(fmt.Sprintf("Salvar %d trecho(s) alterado(s)?", n)), ""}

	var note []string
	if text := m.reformatNote(); text != "" {
		for _, l := range wrap(text, width-2) {
			note = append(note, "  "+warnStyle.Render(l))
		}
	}
	keys := []string{"", "  " + titleStyle.Render("[s] salvar   [n] voltar") + dimStyle.Render("   ↑↓ rolar")}

	avail := maxInt(height-len(lines)-len(note)-len(keys), 1)
	start := clamp(m.diffScroll, 0, maxInt(len(m.diff)-avail, 0))
	end := minInt(start+avail, len(m.diff))
	for _, d := range m.diff[start:end] {
		text := truncate(string(d.op)+" "+d.text, width-1)
		switch d.op {
		case '+':
			text = addStyle.Render(text)
		case '-':
			text = delStyle.Render(text)
		case '@':
			text = dimStyle.Render("── " + d.text + " " + strings.Repeat("─", maxInt(width-lipgloss.Width(d.text)-5, 0)))
		}
		lines = append(lines, text)
	}
	lines = append(lines, note...)
	lines = append(lines, keys...)
	return clip(lines, height)
}

func (m Model) renderFooter() string {
	var lines []string
	lines = append(lines, borderStyle.Render(strings.Repeat("─", maxInt(m.width, 10))))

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

	if m.message != "" {
		style := okStyle
		if m.messageErr {
			style = errorStyle
		}
		for _, l := range wrap(m.message, m.width) {
			lines = append(lines, style.Render(l))
		}
	}
	lines = append(lines, dimStyle.Render(truncate(m.keyHints(), m.width)))
	return strings.Join(lines, "\n")
}

// keyHints lista os atalhos válidos no contexto atual.
func (m Model) keyHints() string {
	if m.mode != modeBrowse {
		return ""
	}
	exit := "Esc voltar ao monitoramento"
	if m.opts.Standalone {
		exit = "Esc sair"
	}
	if m.focus == focusNav {
		hints := "Tab formulário · ↑↓ navegar"
		if len(m.nav) > 0 {
			switch m.nav[m.navIdx].kind {
			case itemWatcher:
				hints += " · n novo · d remover"
			case itemWatchersHeader, itemNewWatcher:
				hints += " · n novo watcher"
			}
		}
		return hints + " · w salvar · u desfazer · r reler · " + exit
	}

	hints := "Tab navegação · ↑↓ campo"
	if len(m.rows) > 0 {
		if f := m.rows[m.rowIdx].field; f != nil {
			switch f.Kind {
			case config.KindBool:
				hints += " · Espaço alterna"
			case config.KindChoice:
				hints += " · ←→ opção"
			case config.KindStringList:
			default:
				hints += " · ⏎ editar"
			}
			if !f.Required {
				hints += " · x padrão"
			}
		}
	}
	return hints + " · w salvar · u desfazer · Esc navegação"
}

func clip(lines []string, height int) string {
	if len(lines) > height {
		lines = lines[:height]
	}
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

func pad(s string, width int) string {
	if w := lipgloss.Width(s); w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return s
}
