package configedit

import (
	"context"
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/watchflow/watchflow/internal/config"
	"github.com/watchflow/watchflow/internal/ipc"
)

// CloseMsg avisa a TUI de monitoramento que o usuário saiu do modo
// Configuração (Esc), quando ele foi aberto a partir dela.
type CloseMsg struct{}

// Reloader pede ao daemon que releia a configuração. ipc.Client o implementa.
type Reloader interface {
	Reload(ctx context.Context) (*ipc.ReloadResponse, error)
}

// Options configura o modo Configuração.
type Options struct {
	// Standalone indica que o modo foi aberto por 'watchflow config edit':
	// sair encerra o programa em vez de voltar ao monitoramento.
	Standalone bool
	// Reloader, se presente, é chamado depois de salvar. Sem daemon no ar a
	// chamada falha e a tela só avisa: o arquivo já foi gravado.
	Reloader Reloader
}

type focusArea int

const (
	focusNav focusArea = iota
	focusForm
)

// mode é a interação em curso. Fora de modeBrowse, as teclas vão para o
// diálogo aberto.
type mode int

const (
	modeBrowse mode = iota
	modeInput
	modeChecklist
	modeConfirm
	modeDiff
	modeConflict
	modeList
	modePicker
)

// inputPurpose diz o que a caixa de texto está editando.
type inputPurpose int

const (
	inputField inputPurpose = iota
	inputNewWatcherName
	inputNewWatcherPath
	inputNewPipelineName
	inputPipelineRename
	inputListAdd
	inputListEdit
)

// navWidth é a largura fixa da coluna de navegação.
const navWidth = 24

// Model é o estado do modo Configuração.
type Model struct {
	path string
	opts Options

	doc    *document
	fatal  error
	nav    []navItem
	navIdx int
	rows   []row
	rowIdx int
	focus  focusArea
	width  int
	height int

	message    string
	messageErr bool

	// undo guarda o rascunho serializado antes de cada edição.
	undo [][]byte

	mode mode

	// Caixa de texto (modeInput).
	input        textinput.Model
	inputPurpose inputPurpose
	inputRow     row
	inputErr     string
	newName      string

	// Lista de marcação de pipelines (modeChecklist).
	checks   []checkItem
	checkIdx int
	checkRow row

	// Confirmação genérica (modeConfirm).
	confirmText string
	onConfirm   func(Model) (Model, tea.Cmd)

	// Diff antes de salvar (modeDiff).
	diff       []diffLine
	diffScroll int
	pending    []byte
	reformats  bool // pending é o rascunho inteiro reserializado (sem preservar formato)

	// stepView, quando não nil, é o passo aberto no formulário (drill-down
	// a partir do pipeline).
	stepView config.NodePath

	// Editor de listas (modeList).
	listPath  config.NodePath
	listField *config.Field
	listTitle string
	listIdx   int

	// Seletor de uma opção (modePicker).
	pickTitle string
	pickItems []pickItem
	pickIdx   int
	onPick    func(Model, int) (Model, tea.Cmd)
}

type pickItem struct {
	label  string
	detail string
}

type checkItem struct {
	name string
	on   bool
}

// New abre o arquivo de configuração em path.
func New(path string, opts Options) Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.CharLimit = 1024
	// Cursor fixo: piscar exige repassar as mensagens de timer do cursor, e a
	// TUI de monitoramento só encaminha teclas para este modo.
	ti.Cursor.SetMode(cursor.CursorStatic)
	m := Model{path: config.ExpandPath(path), opts: opts, width: 100, height: 30, input: ti}
	return m.reload()
}

// Dirty informa se há alterações não salvas.
func (m Model) Dirty() bool {
	return m.doc != nil && m.doc.dirty()
}

// reload relê o arquivo do disco, descartando o rascunho e mantendo a
// seleção quando possível.
func (m Model) reload() Model {
	doc, err := loadDocument(m.path)
	m.doc, m.fatal = doc, err
	m.undo = nil
	m.mode = modeBrowse
	if err != nil {
		m.nav, m.rows = nil, nil
		return m
	}
	return m.rebuild()
}

// rebuild recalcula navegação e formulário a partir do rascunho, mantendo o
// item e a linha selecionados.
func (m Model) rebuild() Model {
	prev := ""
	if m.navIdx < len(m.nav) {
		prev = m.nav[m.navIdx].path.String()
	}
	m.nav = m.doc.navItems()
	idx := clamp(m.navIdx, 0, len(m.nav)-1)
	for i, it := range m.nav {
		if it.path.String() == prev {
			idx = i
		}
	}
	m.navIdx = idx
	if m.stepView != nil && (config.Lookup(m.doc.doc, m.stepView) == nil || !hasPrefix(m.stepView, m.nav[idx].path)) {
		m.stepView = nil
	}
	if m.stepView != nil {
		m.rows = m.doc.stepRows(m.stepView)
	} else {
		m.rows = m.doc.rows(m.nav[idx])
	}
	m.rowIdx = clamp(m.rowIdx, 0, maxInt(len(m.rows)-1, 0))
	return m
}

// openStep mostra o formulário do passo em stepPath.
func (m Model) openStep(stepPath config.NodePath) Model {
	m.stepView = stepPath
	m.rows = m.doc.stepRows(stepPath)
	m.rowIdx = 0
	m.focus = focusForm
	return m
}

// closeStep volta do passo ao formulário do pipeline, com o cursor nele.
func (m Model) closeStep() Model {
	step := m.stepView
	m.stepView = nil
	m.rows = m.doc.rows(m.nav[m.navIdx])
	for i, r := range m.rows {
		if r.kind == rowStep && r.path.String() == step.String() {
			m.rowIdx = i
		}
	}
	return m
}

func (m Model) selectItem(i int) Model {
	if i < 0 || i >= len(m.nav) {
		return m
	}
	m.navIdx = i
	m.stepView = nil
	m.rows = m.doc.rows(m.nav[i])
	m.rowIdx = 0
	return m
}

// selectPath leva a seleção ao item de navegação em navPath e, se possível,
// à linha em rowPath.
func (m Model) selectPath(navPath, rowPath config.NodePath) Model {
	for i, it := range m.nav {
		if it.path.String() != navPath.String() {
			continue
		}
		m = m.selectItem(i)
		for j, r := range m.rows {
			if rowPath != nil && hasPrefix(rowPath, r.path) {
				m.rowIdx = j
				m.focus = focusForm
			}
		}
		return m
	}
	return m
}

func (m Model) say(text string) Model {
	m.message, m.messageErr = text, false
	return m
}

func (m Model) fail(text string) Model {
	m.message, m.messageErr = text, true
	return m
}

// Init satisfaz tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// Update processa teclas, redimensionamento e o resultado do reload.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.Width = m.inputWidth()
		return m, nil
	case reloadDoneMsg:
		return m.handleReloadDone(msg), nil
	case tea.KeyMsg:
		if msg.String() != "ctrl+c" || m.mode == modeBrowse {
			m.message = ""
		}
		switch m.mode {
		case modeInput:
			return m.handleInputKey(msg)
		case modeChecklist:
			return m.handleChecklistKey(msg)
		case modeConfirm:
			return m.handleConfirmKey(msg)
		case modeDiff:
			return m.handleDiffKey(msg)
		case modeConflict:
			return m.handleConflictKey(msg)
		case modeList:
			return m.handleListKey(msg)
		case modePicker:
			return m.handlePickerKey(msg)
		}
		return m.handleBrowseKey(msg)
	}
	return m, nil
}

// leave sai do modo (encerra o programa ou volta ao monitoramento).
func (m Model) leave() (Model, tea.Cmd) {
	if m.opts.Standalone {
		return m, tea.Quit
	}
	return m, func() tea.Msg { return CloseMsg{} }
}

// guardDirty executa action direto se não houver alterações; senão pede
// confirmação para descartá-las.
func (m Model) guardDirty(question string, action func(Model) (Model, tea.Cmd)) (Model, tea.Cmd) {
	if !m.Dirty() {
		return action(m)
	}
	return m.ask(question+" As alterações não salvas serão perdidas.", action), nil
}

func (m Model) ask(question string, action func(Model) (Model, tea.Cmd)) Model {
	m.mode = modeConfirm
	m.confirmText = question
	m.onConfirm = action
	return m
}

func (m Model) handleBrowseKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "q":
		return m.guardDirty("Sair?", func(m Model) (Model, tea.Cmd) { return m, tea.Quit })
	case "esc":
		if m.stepView != nil {
			return m.closeStep(), nil
		}
		if m.focus == focusForm {
			m.focus = focusNav
			return m, nil
		}
		return m.guardDirty("Sair do modo Configuração?", Model.leave)
	case "r":
		return m.guardDirty("Reler o arquivo do disco?", func(m Model) (Model, tea.Cmd) {
			m = m.reload()
			if m.fatal == nil {
				m = m.say("arquivo relido do disco")
			}
			return m, nil
		})
	}

	if m.fatal != nil {
		return m, nil
	}

	switch msg.String() {
	case "w", "ctrl+s":
		return m.startSave()
	case "u", "ctrl+z":
		return m.undoLast(), nil
	case "tab", "shift+tab":
		if m.focus == focusNav && len(m.rows) > 0 {
			m.focus = focusForm
		} else {
			m.focus = focusNav
		}
		return m, nil
	case "up", "k":
		return m.move(-1), nil
	case "down", "j":
		return m.move(1), nil
	case "home", "g":
		return m.move(-len(m.nav) - len(m.rows)), nil
	case "end", "G":
		return m.move(len(m.nav) + len(m.rows)), nil
	}

	if m.focus == focusNav {
		return m.handleNavKey(msg)
	}
	return m.handleFormKey(msg)
}

func (m Model) handleNavKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	it := m.nav[m.navIdx]
	switch msg.String() {
	case "enter", "right", "l":
		switch it.kind {
		case itemNewWatcher:
			return m.startNewWatcher(), nil
		case itemNewPipeline:
			return m.startNewPipeline(), nil
		}
		if len(m.rows) > 0 {
			m.focus = focusForm
		}
	case "n":
		switch it.kind {
		case itemWatcher, itemWatchersHeader, itemNewWatcher:
			return m.startNewWatcher(), nil
		case itemPipeline, itemPipelinesHeader, itemNewPipeline:
			return m.startNewPipeline(), nil
		}
	case "d", "delete":
		switch it.kind {
		case itemWatcher:
			return m.askDeleteWatcher(it), nil
		case itemPipeline:
			return m.askDeletePipeline(it), nil
		}
	}
	return m, nil
}

func (m Model) handleFormKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if len(m.rows) == 0 {
		return m, nil
	}
	r := m.rows[m.rowIdx]
	if r.kind == rowStep || (m.nav[m.navIdx].kind == itemPipeline && m.stepView == nil) {
		switch msg.String() {
		case "a":
			return m.startAddStep(r), nil
		case "d":
			if r.kind == rowStep && r.step >= 0 {
				return m.askDeleteStep(r), nil
			}
		case "K", "shift+up":
			if r.kind == rowStep && r.step >= 0 {
				return m.moveStep(r, -1), nil
			}
		case "J", "shift+down":
			if r.kind == rowStep && r.step >= 0 {
				return m.moveStep(r, 1), nil
			}
		}
	}
	switch msg.String() {
	case "enter":
		return m.activate(r), nil
	case " ":
		if r.field != nil && r.field.Kind == config.KindBool {
			return m.toggleBool(r), nil
		}
		return m.activate(r), nil
	case "right", "l":
		if r.field != nil && r.field.Kind == config.KindChoice {
			return m.cycleChoice(r, 1), nil
		}
	case "left", "h":
		if r.field != nil && r.field.Kind == config.KindChoice {
			return m.cycleChoice(r, -1), nil
		}
		if m.stepView != nil {
			return m.closeStep(), nil
		}
		m.focus = focusNav
	case "x", "backspace", "delete":
		return m.resetToDefault(r), nil
	}
	return m, nil
}

func (m Model) move(delta int) Model {
	if m.focus == focusForm {
		m.rowIdx = clamp(m.rowIdx+delta, 0, len(m.rows)-1)
		return m
	}
	return m.selectItem(clamp(m.navIdx+delta, 0, len(m.nav)-1))
}

func (m Model) handleConfirmKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch strings.ToLower(msg.String()) {
	case "s", "y", "enter":
		m.mode = modeBrowse
		action := m.onConfirm
		m.onConfirm = nil
		return action(m)
	case "n", "esc":
		m.mode = modeBrowse
		m.onConfirm = nil
	case "ctrl+c":
		// Segundo Ctrl+C sai de vez, sem perguntar de novo.
		return m, tea.Quit
	}
	return m, nil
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
