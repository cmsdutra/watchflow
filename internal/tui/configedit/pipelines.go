package configedit

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"gopkg.in/yaml.v3"

	"github.com/watchflow/watchflow/internal/config"
)

var pipelinesPath = config.NodePath{"pipelines"}

// checkPipelineName garante nome não vazio, sem espaços e único (exceto o
// próprio pipeline, quando renomeado).
func (m Model) checkPipelineName(name, self string) error {
	if name == "" {
		return fmt.Errorf("o nome é obrigatório")
	}
	if strings.ContainsAny(name, " \t") {
		return fmt.Errorf("use um nome sem espaços (ex.: vault-sync)")
	}
	if name != self && config.Lookup(m.doc.doc, pipelinesPath.Child(name)) != nil {
		return fmt.Errorf("já existe um pipeline chamado '%s'", name)
	}
	return nil
}

func (m Model) startNewPipeline() Model {
	return m.startInput(inputNewPipelineName, row{label: "Nome", field: &pipelineNameField}, "")
}

// defaultPipelineNode monta um pipeline novo com os passos do embutido.
func defaultPipelineNode() *yaml.Node {
	p := config.DefaultPipeline()
	steps := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, s := range p.Steps {
		steps.Content = append(steps.Content, stepNode(s.Action))
	}
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "timeout"},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: p.Timeout, Style: yaml.DoubleQuotedStyle},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "steps"},
		steps,
	}}
}

func stepNode(action string) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "action"},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: action, Style: yaml.DoubleQuotedStyle},
	}}
}

func (m Model) createPipeline(name string) Model {
	m.mode = modeBrowse
	m.input.Blur()
	next, err := m.apply(func(doc *yaml.Node) error {
		return config.InsertMapItem(doc, pipelinesPath, name, defaultPipelineNode())
	})
	if err != nil {
		return next.fail(err.Error())
	}
	next = next.selectPath(pipelinesPath.Child(name), nil)
	next.focus = focusForm
	return next.say(fmt.Sprintf("pipeline '%s' criado com os passos Git padrão; marque-o em um watcher para usá-lo", name))
}

// renamePipeline troca o nome do pipeline e atualiza os watchers que o usam.
func (m Model) renamePipeline(from, to string) Model {
	m.mode = modeBrowse
	m.input.Blur()
	if from == to {
		return m
	}
	next, err := m.apply(func(doc *yaml.Node) error {
		if err := config.RenameMapKey(doc, pipelinesPath, from, to); err != nil {
			return err
		}
		seq := config.Lookup(doc, config.NodePath{"watchers"})
		if seq == nil {
			return nil
		}
		for i := range seq.Content {
			refsPath := config.NodePath{"watchers", i, "pipelines"}
			refs := seqValues(config.Lookup(doc, refsPath))
			changed := false
			for j, r := range refs {
				if r == from {
					refs[j], changed = to, true
				}
			}
			if changed {
				if err := config.SetSeq(doc, refsPath, refs); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return next.fail(err.Error())
	}
	next = next.selectPath(pipelinesPath.Child(to), nil)
	next.focus = focusForm
	return next.say(fmt.Sprintf("pipeline renomeado para '%s'", to))
}

func (m Model) askDeletePipeline(it navItem) Model {
	if used := m.doc.watchersUsing(it.label); len(used) > 0 {
		return m.fail(fmt.Sprintf("'%s' é usado por %s; desmarque-o nesses watchers antes de remover", it.label, strings.Join(used, ", ")))
	}
	path := it.path
	return m.ask(fmt.Sprintf("Remover o pipeline '%s'?", it.label), func(m Model) (Model, tea.Cmd) {
		next, err := m.apply(func(doc *yaml.Node) error { return config.DeleteAt(doc, path) })
		if err != nil {
			return next.fail(err.Error()), nil
		}
		return next.say(fmt.Sprintf("pipeline '%s' removido do rascunho", it.label)), nil
	})
}

// stepsPathOf devolve o caminho da lista de passos do pipeline selecionado.
func (m Model) stepsPathOf() config.NodePath {
	return m.nav[m.navIdx].path.Child("steps")
}

// startAddStep abre o seletor de ação; o passo novo entra depois de r (ou no
// fim, se r não for um passo).
func (m Model) startAddStep(r row) Model {
	at := -1
	if r.kind == rowStep && r.step >= 0 {
		at = r.step + 1
	}
	items := make([]pickItem, 0, len(config.Actions))
	for _, a := range config.Actions {
		items = append(items, pickItem{label: a.Name, detail: a.Summary})
	}
	stepsPath := m.stepsPathOf()

	return m.pick("Adicionar passo", items, func(m Model, i int) (Model, tea.Cmd) {
		action := config.Actions[i].Name
		var newIdx int
		next, err := m.apply(func(doc *yaml.Node) error {
			if err := config.AppendSeqItem(doc, stepsPath, stepNode(action)); err != nil {
				return err
			}
			last := len(config.Lookup(doc, stepsPath).Content) - 1
			newIdx = last
			if at >= 0 && at < last {
				newIdx = at
				return config.MoveSeqItem(doc, stepsPath, last, at)
			}
			return nil
		})
		if err != nil {
			return next.fail(err.Error()), nil
		}
		// Abre o passo novo: algumas ações (mirror.sync) exigem parâmetros.
		next = next.openStep(stepsPath.Child(newIdx))
		return next.say(fmt.Sprintf("passo %s adicionado na posição %d", action, newIdx+1)), nil
	})
}

func (m Model) askDeleteStep(r row) Model {
	q := fmt.Sprintf("Remover o passo %s?", strings.TrimSpace(r.label))
	path := r.path
	return m.ask(q, func(m Model) (Model, tea.Cmd) {
		next, err := m.apply(func(doc *yaml.Node) error { return config.DeleteAt(doc, path) })
		if err != nil {
			return next.fail(err.Error()), nil
		}
		return next.say("passo removido"), nil
	})
}

// moveStep sobe (dir -1) ou desce (dir 1) o passo, com o cursor junto.
func (m Model) moveStep(r row, dir int) Model {
	steps := config.Lookup(m.doc.doc, m.stepsPathOf())
	to := r.step + dir
	if steps == nil || to < 0 || to >= len(steps.Content) {
		return m
	}
	stepsPath := m.stepsPathOf()
	next, err := m.apply(func(doc *yaml.Node) error { return config.MoveSeqItem(doc, stepsPath, r.step, to) })
	if err != nil {
		return next.fail(err.Error())
	}
	next.rowIdx = clamp(next.rowIdx+dir, 0, len(next.rows)-1)
	return next
}

// askCopyMirrorFilters copia include e exclude deste passo mirror.sync para
// a outra ponta do par.
func (m Model) askCopyMirrorFilters(r row) Model {
	partner := r.partner
	label := fmt.Sprintf("%s (passo %d)", partner[1], partner[3].(int)+1)
	src := r.path
	return m.ask(fmt.Sprintf("Copiar include e exclude deste passo para %s? Os filtros de lá serão substituídos.", label),
		func(m Model) (Model, tea.Cmd) {
			next, err := m.apply(func(doc *yaml.Node) error {
				for _, key := range []string{"include", "exclude"} {
					items := seqValues(config.Lookup(doc, src.Child("params").Child(key)))
					dst := partner.Child("params").Child(key)
					if len(items) == 0 {
						if err := deleteIfPresent(doc, dst); err != nil {
							return err
						}
						continue
					}
					if err := config.SetSeq(doc, dst, items); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return next.fail(err.Error()), nil
			}
			return next.say("include e exclude copiados para " + label), nil
		})
}

// pick abre o seletor de uma opção.
func (m Model) pick(title string, items []pickItem, onPick func(Model, int) (Model, tea.Cmd)) Model {
	m.mode = modePicker
	m.pickTitle = title
	m.pickItems = items
	m.pickIdx = 0
	m.onPick = onPick
	return m
}

func (m Model) handlePickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		m.pickIdx = clamp(m.pickIdx-1, 0, len(m.pickItems)-1)
	case "down", "j":
		m.pickIdx = clamp(m.pickIdx+1, 0, len(m.pickItems)-1)
	case "enter", " ":
		m.mode = modeBrowse
		action := m.onPick
		m.onPick = nil
		return action(m, m.pickIdx)
	case "esc":
		m.mode = modeBrowse
		m.onPick = nil
	case "ctrl+c":
		return m, tea.Quit
	}
	return m, nil
}
