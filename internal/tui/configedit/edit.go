package configedit

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"gopkg.in/yaml.v3"

	"github.com/watchflow/watchflow/internal/config"
)

// apply executa uma edição no rascunho. Se ela falhar, o rascunho volta ao
// estado anterior; se der certo, o estado anterior vai para a pilha de
// desfazer e a validação é refeita.
func (m Model) apply(edit func(doc *yaml.Node) error) (Model, error) {
	before := m.doc.encoded()
	if err := edit(m.doc.doc); err != nil {
		m.restore(before)
		return m, err
	}
	if string(m.doc.encoded()) == string(before) {
		return m, nil
	}
	m.undo = append(m.undo, before)
	m.doc.analyze()
	return m.rebuild(), nil
}

// restore substitui o rascunho pelo conteúdo serializado data.
func (m Model) restore(data []byte) {
	if doc, err := config.ParseDocument(data); err == nil {
		m.doc.doc = doc
	}
}

func (m Model) undoLast() Model {
	if len(m.undo) == 0 {
		return m.say("nada a desfazer")
	}
	last := m.undo[len(m.undo)-1]
	m.undo = m.undo[:len(m.undo)-1]
	m.restore(last)
	m.doc.analyze()
	return m.rebuild().say("alteração desfeita")
}

// activate inicia a edição da linha conforme o tipo do campo.
func (m Model) activate(r row) Model {
	switch r.kind {
	case rowStep:
		if r.step < 0 {
			return m.startAddStep(r)
		}
		return m.openStep(r.path)
	case rowPipelineName:
		name, _ := r.path[len(r.path)-1].(string)
		return m.startInput(inputPipelineRename, r, name)
	case rowMirrorPair:
		return m.askCopyMirrorFilters(r)
	case rowStepAction:
		return m.fail("para trocar a ação, remova o passo (d no pipeline) e adicione outro (a)")
	case rowUnknown:
		return m.fail("chave fora do schema: edite direto no arquivo")
	case rowField:
	default:
		return m
	}

	switch r.field.Kind {
	case config.KindBool:
		return m.toggleBool(r)
	case config.KindChoice:
		return m.cycleChoice(r, 1)
	case config.KindPipelineRefs:
		return m.startChecklist(r)
	case config.KindStringList:
		return m.openList(r)
	}
	return m.startInput(inputField, r, currentScalar(m.doc.doc, r))
}

// currentScalar devolve o valor gravado do campo, ou "" se ele estiver
// omitido (a caixa de texto mostra então o padrão como dica).
func currentScalar(doc *yaml.Node, r row) string {
	if n := config.Lookup(doc, r.path); n != nil && n.Kind == yaml.ScalarNode {
		return n.Value
	}
	return ""
}

// effectiveScalar devolve o valor gravado ou, se omitido, o padrão.
func effectiveScalar(doc *yaml.Node, r row) string {
	if v := currentScalar(doc, r); v != "" {
		return v
	}
	return r.field.Default
}

func (m Model) startInput(purpose inputPurpose, r row, value string) Model {
	m.mode = modeInput
	m.inputPurpose = purpose
	m.inputRow = r
	m.inputErr = ""
	m.input.SetValue(value)
	m.input.Placeholder = ""
	if r.field != nil {
		m.input.Placeholder = r.field.Default
	}
	m.input.Width = m.inputWidth()
	m.input.CursorEnd()
	m.input.Focus()
	return m
}

// inputWidth é a largura útil da caixa de texto. Precisa ser definida antes
// do Update do textinput, que calcula a rolagem do texto a partir dela.
func (m Model) inputWidth() int {
	// navegação + separador + marcador + rótulo mais longo + folga
	return maxInt(m.width-navWidth-3-28, 10)
}

func (m Model) handleInputKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeBrowse
		if m.inputPurpose == inputListAdd || m.inputPurpose == inputListEdit {
			m.mode = modeList
		}
		m.input.Blur()
		return m, nil
	case "enter":
		return m.commitInput(), nil
	case "ctrl+c":
		return m, tea.Quit
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	m.inputErr = ""
	return m, cmd
}

func (m Model) commitInput() Model {
	value := strings.TrimSpace(m.input.Value())
	switch m.inputPurpose {
	case inputNewWatcherName:
		if err := m.checkWatcherName(value, -1); err != nil {
			m.inputErr = err.Error()
			return m
		}
		m.newName = value
		pathField := config.WatcherSection.Field("path")
		return m.startInput(inputNewWatcherPath, row{label: pathField.Label, field: pathField}, "")
	case inputNewWatcherPath:
		if err := config.WatcherSection.Field("path").Validate(value); err != nil {
			m.inputErr = err.Error()
			return m
		}
		return m.createWatcher(m.newName, value)
	case inputNewPipelineName:
		if err := m.checkPipelineName(value, ""); err != nil {
			m.inputErr = err.Error()
			return m
		}
		return m.createPipeline(value)
	case inputPipelineRename:
		old, _ := m.inputRow.path[len(m.inputRow.path)-1].(string)
		if err := m.checkPipelineName(value, old); err != nil {
			m.inputErr = err.Error()
			return m
		}
		return m.renamePipeline(old, value)
	case inputListAdd, inputListEdit:
		return m.commitListItem(value)
	}

	r := m.inputRow
	if err := r.field.Validate(value); err != nil {
		m.inputErr = err.Error()
		return m
	}
	if r.field.Key == "name" && len(r.path) >= 2 {
		if idx, ok := r.path[1].(int); ok {
			if err := m.checkWatcherName(value, idx); err != nil {
				m.inputErr = err.Error()
				return m
			}
		}
	}

	m.mode = modeBrowse
	m.input.Blur()
	next, err := m.apply(func(doc *yaml.Node) error {
		if value == "" {
			return deleteIfPresent(doc, r.path)
		}
		return config.SetScalar(doc, r.path, value, r.field.Kind.ScalarKind())
	})
	if err != nil {
		return next.fail(err.Error())
	}
	return next
}

// checkWatcherName garante nome único entre os watchers (exceto o de índice
// self, que está sendo renomeado).
func (m Model) checkWatcherName(name string, self int) error {
	if err := config.WatcherSection.Field("name").Validate(name); err != nil {
		return err
	}
	idx := config.FindSeqItemByKey(m.doc.doc, config.NodePath{"watchers"}, "name", name)
	if idx >= 0 && idx != self {
		return fmt.Errorf("já existe um watcher chamado '%s'", name)
	}
	return nil
}

func deleteIfPresent(doc *yaml.Node, path config.NodePath) error {
	if config.Lookup(doc, path) == nil {
		return nil
	}
	return config.DeleteAt(doc, path)
}

func (m Model) toggleBool(r row) Model {
	next := "true"
	if effectiveScalar(m.doc.doc, r) == "true" {
		next = "false"
	}
	m, err := m.apply(func(doc *yaml.Node) error {
		return config.SetScalar(doc, r.path, next, config.ScalarBool)
	})
	if err != nil {
		return m.fail(err.Error())
	}
	return m
}

func (m Model) cycleChoice(r row, dir int) Model {
	choices := r.field.Choices
	cur := effectiveScalar(m.doc.doc, r)
	idx := 0
	for i, c := range choices {
		if c == cur {
			idx = i
		}
	}
	next := choices[(idx+dir+len(choices))%len(choices)]
	m, err := m.apply(func(doc *yaml.Node) error {
		return config.SetScalar(doc, r.path, next, config.ScalarString)
	})
	if err != nil {
		return m.fail(err.Error())
	}
	return m
}

// resetToDefault remove a chave do arquivo, voltando ao valor padrão.
func (m Model) resetToDefault(r row) Model {
	if r.field == nil || config.Lookup(m.doc.doc, r.path) == nil {
		return m
	}
	if r.field.Required {
		return m.fail(r.field.Key + " é obrigatório e não tem padrão")
	}
	m, err := m.apply(func(doc *yaml.Node) error { return config.DeleteAt(doc, r.path) })
	if err != nil {
		return m.fail(err.Error())
	}
	return m.say(r.field.Key + " voltou ao padrão")
}

// startChecklist abre a lista de marcação dos pipelines de um watcher.
func (m Model) startChecklist(r row) Model {
	selected := map[string]bool{}
	for _, name := range seqValues(config.Lookup(m.doc.doc, r.path)) {
		selected[name] = true
	}
	m.checks = nil
	for _, name := range m.doc.pipelineNames() {
		m.checks = append(m.checks, checkItem{name: name, on: selected[name]})
	}
	if len(m.checks) == 0 {
		return m.fail("nenhum pipeline declarado; o watcher usa o pipeline Git embutido")
	}
	m.mode = modeChecklist
	m.checkIdx = 0
	m.checkRow = r
	return m
}

func (m Model) handleChecklistKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		m.checkIdx = clamp(m.checkIdx-1, 0, len(m.checks)-1)
	case "down", "j":
		m.checkIdx = clamp(m.checkIdx+1, 0, len(m.checks)-1)
	case " ", "x":
		checks := append([]checkItem(nil), m.checks...)
		checks[m.checkIdx].on = !checks[m.checkIdx].on
		m.checks = checks
	case "esc":
		m.mode = modeBrowse
	case "ctrl+c":
		return m, tea.Quit
	case "enter":
		var names []string
		for _, c := range m.checks {
			if c.on {
				names = append(names, c.name)
			}
		}
		m.mode = modeBrowse
		path := m.checkRow.path
		next, err := m.apply(func(doc *yaml.Node) error {
			if len(names) == 0 {
				return deleteIfPresent(doc, path)
			}
			return config.SetSeq(doc, path, names)
		})
		if err != nil {
			return next.fail(err.Error()), nil
		}
		if len(names) == 0 {
			next = next.say("sem pipelines marcados: o watcher usará o pipeline Git embutido")
		}
		return next, nil
	}
	return m, nil
}

func (m Model) startNewWatcher() Model {
	nameField := config.WatcherSection.Field("name")
	return m.startInput(inputNewWatcherName, row{label: nameField.Label, field: nameField}, "")
}

// createWatcher acrescenta um watcher com os padrões e o seleciona.
func (m Model) createWatcher(name, path string) Model {
	w := config.WatcherConfig{Name: name, Path: path, Ignore: config.DefaultIgnorePatterns}
	// Com um único pipeline declarado, ele é a escolha óbvia; com vários, o
	// usuário marca depois. Sem nenhum referenciado, vale o embutido.
	pipelines := m.doc.pipelineNames()
	if len(pipelines) == 1 {
		w.Pipelines = pipelines
	}

	m.mode = modeBrowse
	m.input.Blur()
	next, err := m.apply(func(doc *yaml.Node) error {
		if err := config.AppendSeqItem(doc, config.NodePath{"watchers"}, config.NewWatcherNode(w)); err != nil {
			return err
		}
		if len(w.Pipelines) == 0 {
			idx := config.FindSeqItemByKey(doc, config.NodePath{"watchers"}, "name", name)
			return config.DeleteAt(doc, config.NodePath{"watchers", idx, "pipelines"})
		}
		return nil
	})
	if err != nil {
		return next.fail(err.Error())
	}
	idx := config.FindSeqItemByKey(next.doc.doc, config.NodePath{"watchers"}, "name", name)
	next = next.selectPath(config.NodePath{"watchers", idx}, nil)
	next.focus = focusForm
	return next.say(fmt.Sprintf("watcher '%s' criado; revise os campos e salve com w", name))
}

func (m Model) askDeleteWatcher(it navItem) Model {
	q := fmt.Sprintf("Remover o watcher '%s'? Ele só sai do arquivo; a pasta e o repositório não são tocados.", it.label)
	path := it.path
	return m.ask(q, func(m Model) (Model, tea.Cmd) {
		next, err := m.apply(func(doc *yaml.Node) error { return config.DeleteAt(doc, path) })
		if err != nil {
			return next.fail(err.Error()), nil
		}
		return next.say(fmt.Sprintf("watcher '%s' removido do rascunho", it.label)), nil
	})
}
