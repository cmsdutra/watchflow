package configedit

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"gopkg.in/yaml.v3"

	"github.com/watchflow/watchflow/internal/config"
)

// openList abre o editor da lista de textos da linha r (ignore, include,
// exclude). Cada alteração vai direto para o rascunho e pode ser desfeita.
func (m Model) openList(r row) Model {
	m.mode = modeList
	m.listPath = r.path
	m.listField = r.field
	m.listIdx = 0
	m.listTitle = r.field.Key + " · " + m.listContext()
	return m
}

// listContext descreve onde está a lista (watcher ou pipeline / passo).
func (m Model) listContext() string {
	it := m.nav[m.navIdx]
	if m.stepView != nil {
		idx, _ := m.stepView[3].(int)
		return fmt.Sprintf("%s / passo %d", it.label, idx+1)
	}
	return it.label
}

func (m Model) listItems() []string {
	return seqValues(config.Lookup(m.doc.doc, m.listPath))
}

// setList grava items na lista; vazia, a chave sai do arquivo.
func (m Model) setList(items []string) (Model, error) {
	path := m.listPath
	return m.apply(func(doc *yaml.Node) error {
		if len(items) == 0 {
			return deleteIfPresent(doc, path)
		}
		return config.SetSeq(doc, path, items)
	})
}

func (m Model) handleListKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	items := m.listItems()
	switch msg.String() {
	case "up", "k":
		m.listIdx = clamp(m.listIdx-1, 0, maxInt(len(items)-1, 0))
	case "down", "j":
		m.listIdx = clamp(m.listIdx+1, 0, maxInt(len(items)-1, 0))
	case "a", "o":
		return m.startListInput(inputListAdd, ""), nil
	case "e", "enter":
		if len(items) == 0 {
			return m.startListInput(inputListAdd, ""), nil
		}
		return m.startListInput(inputListEdit, items[m.listIdx]), nil
	case "d", "x", "delete":
		if len(items) == 0 {
			return m, nil
		}
		removed := items[m.listIdx]
		items = append(items[:m.listIdx:m.listIdx], items[m.listIdx+1:]...)
		next, err := m.setList(items)
		if err != nil {
			return next.fail(err.Error()), nil
		}
		next.listIdx = clamp(next.listIdx, 0, maxInt(len(items)-1, 0))
		return next.say(fmt.Sprintf("'%s' removido (u desfaz)", removed)), nil
	case "K", "shift+up":
		return m.moveListItem(-1), nil
	case "J", "shift+down":
		return m.moveListItem(1), nil
	case "u":
		next := m.undoLast()
		next.mode = modeList
		next.listIdx = clamp(next.listIdx, 0, maxInt(len(next.listItems())-1, 0))
		return next, nil
	case "esc", "q":
		m.mode = modeBrowse
	case "ctrl+c":
		return m, tea.Quit
	}
	return m, nil
}

func (m Model) moveListItem(dir int) Model {
	items := m.listItems()
	to := m.listIdx + dir
	if to < 0 || to >= len(items) {
		return m
	}
	items[m.listIdx], items[to] = items[to], items[m.listIdx]
	next, err := m.setList(items)
	if err != nil {
		return next.fail(err.Error())
	}
	next.listIdx = to
	return next
}

func (m Model) startListInput(purpose inputPurpose, value string) Model {
	m = m.startInput(purpose, row{label: m.listField.Label, field: m.listField}, value)
	m.input.Placeholder = "ex.: **/*.md"
	return m
}

// commitListItem grava o item digitado (novo ou editado) e volta à lista.
func (m Model) commitListItem(value string) Model {
	if err := m.listField.ValidateItem(value); err != nil {
		m.inputErr = err.Error()
		return m
	}
	items := m.listItems()
	for i, it := range items {
		editingThis := m.inputPurpose == inputListEdit && i == m.listIdx
		duplicate := it == value && !editingThis
		if duplicate {
			m.inputErr = fmt.Sprintf("'%s' já está na lista", value)
			return m
		}
	}

	at := m.listIdx
	if m.inputPurpose == inputListEdit {
		items[at] = value
	} else {
		if len(items) > 0 {
			at++
		}
		items = append(items[:at], append([]string{value}, items[at:]...)...)
	}

	m.input.Blur()
	next, err := m.setList(items)
	next.mode = modeList
	if err != nil {
		return next.fail(err.Error())
	}
	next.listIdx = at
	return next
}
