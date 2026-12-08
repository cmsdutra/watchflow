// Package configedit implementa o modo Configuração da TUI: navegação pelo
// config.yaml com validação e avisos (ADR 0001).
//
// A tela trabalha sobre a árvore de nós do YAML, e não sobre a struct Config:
// assim ela abre até arquivos inválidos (mostrando o erro) e as edições das
// próximas versões preservam os comentários do arquivo.
package configedit

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/watchflow/watchflow/internal/config"
)

// itemKind identifica o tipo de entrada da navegação.
type itemKind int

const (
	itemDaemon itemKind = iota
	itemNotifications
	itemWatchersHeader
	itemWatcher
	itemNewWatcher
	itemPipelinesHeader
	itemPipeline
	itemNewPipeline
)

// navItem é uma linha da navegação à esquerda.
type navItem struct {
	kind  itemKind
	label string
	// path aponta o nó do item no documento.
	path config.NodePath
	// indent recua os filhos de Watchers e Pipelines.
	indent bool
}

// row é uma linha do formulário à direita.
type row struct {
	label string
	value string
	// isDefault indica que a chave está omitida e value é o padrão efetivo.
	isDefault bool
	// badge é um indicador curto à direita (ex.: "✓ repo").
	badge     string
	badgeWarn bool
	// problem é o erro de validação imediata do valor, se houver.
	problem string
	help    string
	path    config.NodePath
	// field é o campo registrado que a linha mostra; nil para linhas que não
	// são editáveis como campo (passos, chaves desconhecidas, resumos).
	field *config.Field
	kind  rowKind
	// step é o índice do passo de uma linha rowStep.
	step int
	// partner é a outra ponta do espelho numa linha rowMirrorPair.
	partner config.NodePath
}

// rowKind diz o que a linha representa e, portanto, o que ⏎ faz nela.
type rowKind int

const (
	rowInfo rowKind = iota
	rowField
	rowPipelineName
	rowStep
	rowStepAction
	rowMirrorPair
	rowUnknown
)

// pipelineNameField descreve o nome de um pipeline, que é a chave do mapa
// 'pipelines' e não um campo do schema.
var pipelineNameField = config.Field{
	Key: "nome", Label: "Nome", Kind: config.KindText, Required: true,
	Help: "Nome do pipeline. Renomear atualiza os watchers que o usam.",
}

// document é o rascunho em edição: a árvore de nós, mais o resultado de
// validá-la (configuração, erro e avisos), recalculado a cada mudança.
type document struct {
	path string
	doc  *yaml.Node

	// diskData é o conteúdo do arquivo quando foi lido, e diskHash o seu
	// hash, para detectar alteração externa antes de salvar.
	diskData []byte
	diskHash [sha256.Size]byte
	// baseline é o arquivo lido, reserializado pelo mesmo encoder do
	// rascunho: comparar com ele mostra só o que o usuário mudou.
	baseline []byte

	cfg      *config.Config
	loadErr  error
	warnings []warning
}

// warning é um aviso exibido no rodapé, opcionalmente ligado a um trecho do
// documento para marcar o item correspondente na navegação.
type warning struct {
	text  string
	paths []config.NodePath
}

// touches informa se o aviso aponta para dentro de path.
func (w warning) touches(path config.NodePath) bool {
	for _, p := range w.paths {
		if hasPrefix(p, path) {
			return true
		}
	}
	return false
}

// loadDocument lê e analisa o arquivo. Um YAML com erro de sintaxe é fatal
// (não há árvore para navegar); um YAML válido que reprova na validação do
// daemon abre normalmente, com o erro no rodapé.
func loadDocument(path string) (*document, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- caminho da configuração do próprio usuário
	if err != nil {
		return nil, fmt.Errorf("falha ao ler '%s': %w", path, err)
	}
	doc, err := config.ParseDocument(data)
	if err != nil {
		return nil, err
	}
	baseline, err := config.EncodeDocument(doc)
	if err != nil {
		return nil, err
	}

	d := &document{path: path, doc: doc, diskData: data, diskHash: sha256.Sum256(data), baseline: baseline}
	d.analyze()
	return d, nil
}

// encoded serializa o rascunho.
func (d *document) encoded() []byte {
	out, err := config.EncodeDocument(d.doc)
	if err != nil {
		return nil
	}
	return out
}

// dirty informa se o rascunho difere do arquivo lido.
func (d *document) dirty() bool {
	return !bytes.Equal(d.encoded(), d.baseline)
}

// analyze revalida o rascunho com as regras do daemon e recalcula os avisos.
func (d *document) analyze() {
	d.cfg, d.loadErr = config.LoadBytes(d.encoded(), true)
	d.warnings = nil
	if d.cfg == nil {
		return
	}
	for _, w := range config.RepoWarnings(d.cfg) {
		d.warnings = append(d.warnings, warning{text: w, paths: []config.NodePath{watcherPathFromMessage(d.doc, w)}})
	}
	for _, w := range config.Lint(d.cfg) {
		d.warnings = append(d.warnings, warning{text: w.Message, paths: append([]config.NodePath{w.Path}, w.Related...)})
	}
}

// pipelineNames devolve os pipelines declarados, na ordem do arquivo.
func (d *document) pipelineNames() []string {
	return config.MapKeys(d.doc, config.NodePath{"pipelines"})
}

// watcherPathFromMessage liga um aviso de RepoWarnings ("watcher 'x': ...")
// ao watcher citado.
func watcherPathFromMessage(doc *yaml.Node, msg string) config.NodePath {
	rest, ok := strings.CutPrefix(msg, "watcher '")
	if !ok {
		return nil
	}
	name, _, ok := strings.Cut(rest, "'")
	if !ok {
		return nil
	}
	idx := config.FindSeqItemByKey(doc, config.NodePath{"watchers"}, "name", name)
	if idx < 0 {
		return nil
	}
	return config.NodePath{"watchers", idx}
}

// navItems monta a navegação a partir do documento.
func (d *document) navItems() []navItem {
	items := []navItem{
		{kind: itemDaemon, label: config.DaemonSection.Title, path: config.NodePath{"daemon"}},
		{kind: itemNotifications, label: config.NotificationsSection.Title, path: config.NodePath{"notifications"}},
		{kind: itemWatchersHeader, label: config.WatcherSection.Title, path: config.NodePath{"watchers"}},
	}

	if seq := config.Lookup(d.doc, config.NodePath{"watchers"}); seq != nil && seq.Kind == yaml.SequenceNode {
		for i, w := range seq.Content {
			label := fmt.Sprintf("(sem nome #%d)", i+1)
			if n := config.Lookup(w, config.NodePath{"name"}); n != nil && n.Value != "" {
				label = n.Value
			}
			items = append(items, navItem{kind: itemWatcher, label: label, path: config.NodePath{"watchers", i}, indent: true})
		}
	}
	items = append(items, navItem{kind: itemNewWatcher, label: "+ novo watcher", path: config.NodePath{"watchers", "+"}, indent: true})

	items = append(items, navItem{kind: itemPipelinesHeader, label: config.PipelineSection.Title, path: config.NodePath{"pipelines"}})
	for _, name := range config.MapKeys(d.doc, config.NodePath{"pipelines"}) {
		items = append(items, navItem{kind: itemPipeline, label: name, path: config.NodePath{"pipelines", name}, indent: true})
	}
	items = append(items, navItem{kind: itemNewPipeline, label: "+ novo pipeline", path: config.NodePath{"pipelines", "+"}, indent: true})
	return items
}

// hasWarning informa se algum aviso aponta para dentro de path.
func (d *document) hasWarning(path config.NodePath) bool {
	for _, w := range d.warnings {
		if w.touches(path) {
			return true
		}
	}
	return false
}

func hasPrefix(p, prefix config.NodePath) bool {
	if len(prefix) == 0 || len(p) < len(prefix) {
		return false
	}
	for i := range prefix {
		if p[i] != prefix[i] {
			return false
		}
	}
	return true
}

// title devolve o título do formulário de um item.
func (it navItem) title() string {
	switch it.kind {
	case itemWatcher:
		return "Watcher: " + it.label
	case itemPipeline:
		return "Pipeline: " + it.label
	}
	return it.label
}

// rows monta o formulário do item.
func (d *document) rows(it navItem) []row {
	switch it.kind {
	case itemDaemon:
		return d.sectionRows(&config.DaemonSection, it.path)
	case itemNotifications:
		return d.sectionRows(&config.NotificationsSection, it.path)
	case itemWatcher:
		return d.watcherRows(it.path)
	case itemPipeline:
		return d.pipelineRows(it.path)
	case itemWatchersHeader:
		return d.summaryRows(it.path, "watcher(s)")
	case itemPipelinesHeader:
		return d.summaryRows(it.path, "pipeline(s)")
	case itemNewWatcher:
		return []row{{label: "Novo watcher", value: "⏎ para criar", help: "Pede o nome e a pasta; os demais campos começam com os padrões."}}
	case itemNewPipeline:
		return []row{{label: "Novo pipeline", value: "⏎ para criar", help: "Pede o nome; o pipeline começa com os cinco passos Git do pipeline embutido."}}
	}
	return nil
}

func (d *document) summaryRows(path config.NodePath, noun string) []row {
	n := config.Lookup(d.doc, path)
	count := 0
	if n != nil {
		count = len(n.Content)
		if n.Kind == yaml.MappingNode {
			count /= 2
		}
	}
	return []row{{label: "Total", value: fmt.Sprintf("%d %s", count, noun), help: "Selecione um item na navegação para ver os detalhes."}}
}

// sectionRows monta as linhas dos campos registrados de uma seção, seguidas
// das chaves que o registro não conhece (nada do arquivo fica invisível).
func (d *document) sectionRows(sec *config.Section, path config.NodePath) []row {
	node := config.Lookup(d.doc, path)
	var rows []row
	for i := range sec.Fields {
		rows = append(rows, fieldRow(&sec.Fields[i], node, path))
	}
	return append(rows, unknownRows(node, path, func(k string) bool { return sec.Field(k) != nil })...)
}

func fieldRow(f *config.Field, parent *yaml.Node, parentPath config.NodePath) row {
	r := row{label: f.Label, help: f.Help, path: parentPath.Child(f.Key), field: f, kind: rowField}
	n := config.Lookup(parent, config.NodePath{f.Key})
	if n == nil {
		if f.Default == "" {
			r.value = "—"
			return r
		}
		r.value, r.isDefault = displayScalar(f, f.Default), true
		return r
	}

	switch f.Kind {
	case config.KindStringList, config.KindPipelineRefs:
		items := seqValues(n)
		r.value = listSummary(items)
	default:
		r.value = n.Value
		if n.Kind != yaml.ScalarNode {
			r.value = compactYAML(n)
			r.problem = "esperava um valor simples"
			return r
		}
		if err := f.Validate(n.Value); err != nil {
			r.problem = err.Error()
			return r
		}
		r.value = displayScalar(f, n.Value)
	}
	return r
}

// displayScalar formata um valor escalar para o formulário.
func displayScalar(f *config.Field, v string) string {
	if f.Kind == config.KindBool {
		switch v {
		case "true":
			return "[x]"
		case "false":
			return "[ ]"
		}
	}
	return v
}

func (d *document) watcherRows(path config.NodePath) []row {
	node := config.Lookup(d.doc, path)
	sec := &config.WatcherSection
	var rows []row
	for i := range sec.Fields {
		f := &sec.Fields[i]
		r := fieldRow(f, node, path)
		switch f.Key {
		case "path":
			if !r.isDefault {
				r.badge, r.badgeWarn = pathBadge(r.value)
			}
		case "pipelines":
			r.problem = d.missingPipelines(config.Lookup(node, config.NodePath{"pipelines"}))
		}
		rows = append(rows, r)
	}
	return append(rows, unknownRows(node, path, func(k string) bool { return sec.Field(k) != nil })...)
}

// pathBadge resume a situação da pasta vigiada: existe? é repositório Git?
// tem remoto?
func pathBadge(raw string) (string, bool) {
	p := config.ExpandPath(raw)
	info, err := os.Stat(p)
	switch {
	case err != nil:
		return "✗ não existe", true
	case !info.IsDir():
		return "✗ não é pasta", true
	case !config.IsGitRepo(p):
		return "⚠ sem Git", true
	case !config.HasGitRemote(p):
		return "⚠ sem remoto", true
	}
	return "✓ repo", false
}

func (d *document) missingPipelines(refs *yaml.Node) string {
	if refs == nil {
		return ""
	}
	declared := map[string]bool{}
	for _, k := range config.MapKeys(d.doc, config.NodePath{"pipelines"}) {
		declared[k] = true
	}
	var missing []string
	for _, name := range seqValues(refs) {
		if !declared[name] && name != config.DefaultPipelineName {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "pipeline inexistente: " + strings.Join(missing, ", ")
}

func (d *document) pipelineRows(path config.NodePath) []row {
	node := config.Lookup(d.doc, path)
	sec := &config.PipelineSection
	name, _ := path[len(path)-1].(string)
	rows := []row{{label: "Nome", value: name, path: path, field: &pipelineNameField, kind: rowPipelineName, help: pipelineNameField.Help}}
	if used := d.watchersUsing(name); len(used) > 0 {
		rows[0].badge = "usado por " + strings.Join(used, ", ")
	} else {
		rows[0].badge, rows[0].badgeWarn = "sem uso", true
	}
	for i := range sec.Fields {
		rows = append(rows, fieldRow(&sec.Fields[i], node, path))
	}

	steps := config.Lookup(node, config.NodePath{"steps"})
	if steps == nil || steps.Kind != yaml.SequenceNode || len(steps.Content) == 0 {
		rows = append(rows, row{label: "Passos", value: "nenhum", problem: "o pipeline precisa de ao menos um passo",
			path: path.Child("steps"), kind: rowStep, step: -1, help: "a adiciona um passo."})
	} else {
		for i, s := range steps.Content {
			r := stepRow(i, s, path.Child("steps").Child(i))
			r.kind, r.step = rowStep, i
			rows = append(rows, r)
		}
	}

	known := func(k string) bool { return k == "steps" || sec.Field(k) != nil }
	return append(rows, unknownRows(node, path, known)...)
}

// watchersUsing lista os watchers que referenciam o pipeline name. Um watcher
// sem 'pipelines' usa o embutido ('default').
func (d *document) watchersUsing(name string) []string {
	var out []string
	seq := config.Lookup(d.doc, config.NodePath{"watchers"})
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return nil
	}
	for _, w := range seq.Content {
		refs := config.Lookup(w, config.NodePath{"pipelines"})
		uses := refs == nil && name == config.DefaultPipelineName
		for _, r := range seqValues(refs) {
			if r == name {
				uses = true
			}
		}
		if uses {
			if n := config.Lookup(w, config.NodePath{"name"}); n != nil {
				out = append(out, n.Value)
			}
		}
	}
	return out
}

// stepRows monta o formulário de um passo: a ação, os parâmetros que ela
// aceita (com padrões) e os que a tela não conhece.
func (d *document) stepRows(stepPath config.NodePath) []row {
	step := config.Lookup(d.doc, stepPath)
	action := ""
	if a := config.Lookup(step, config.NodePath{"action"}); a != nil {
		action = a.Value
	}
	paramsPath := stepPath.Child("params")
	params := config.Lookup(step, config.NodePath{"params"})

	spec := config.LookupAction(action)
	head := row{label: "Ação", value: action, kind: rowStepAction, path: stepPath.Child("action")}
	if spec == nil {
		head.problem = fmt.Sprintf("ação '%s' desconhecida", action)
		head.help = "A tela não conhece esta ação; os parâmetros aparecem como YAML."
		rows := []row{head}
		for _, k := range config.MapKeys(params, nil) {
			rows = append(rows, row{label: k, value: compactYAML(config.Lookup(params, config.NodePath{k})),
				kind: rowUnknown, path: paramsPath.Child(k), help: "Parâmetro de ação desconhecida; edite direto no arquivo."})
		}
		return rows
	}
	head.help = spec.Summary + " Para trocar a ação, remova o passo e adicione outro."
	rows := []row{head}

	for i := range spec.Params {
		rows = append(rows, fieldRow(&spec.Params[i], params, paramsPath))
	}

	if action == "mirror.sync" && d.cfg != nil && len(stepPath) == 4 {
		pipeline, _ := stepPath[1].(string)
		idx, _ := stepPath[3].(int)
		if partner, ok := config.MirrorPartner(d.cfg, pipeline, idx); ok {
			label := fmt.Sprintf("%s (passo %d)", partner[1], partner[3].(int)+1)
			rows = append(rows, row{
				label: "Par de espelho", value: label + " · ⏎ copia include/exclude para lá",
				kind: rowMirrorPair, path: stepPath, partner: partner,
				help: "A outra ponta deste espelho. Copiar alinha os filtros das duas pontas; os demais parâmetros não mudam.",
			})
		}
	}

	known := func(k string) bool { return spec.Param(k) != nil }
	for _, r := range unknownRows(params, paramsPath, known) {
		r.problem = fmt.Sprintf("parâmetro não existe em %s", action)
		rows = append(rows, r)
	}
	return rows
}

// stepRow resume um passo: ação e parâmetros principais.
func stepRow(i int, step *yaml.Node, path config.NodePath) row {
	action := ""
	if a := config.Lookup(step, config.NodePath{"action"}); a != nil {
		action = a.Value
	}
	r := row{label: fmt.Sprintf("%d  %s", i+1, action), path: path}
	params := config.Lookup(step, config.NodePath{"params"})

	spec := config.LookupAction(action)
	if spec == nil {
		r.problem = fmt.Sprintf("ação '%s' desconhecida", action)
		r.value = compactYAML(params)
		r.help = "Parâmetros exibidos como YAML: a tela não conhece esta ação."
		return r
	}
	r.help = spec.Summary

	var parts []string
	for _, key := range config.MapKeys(params, nil) {
		v := config.Lookup(params, config.NodePath{key})
		p := spec.Param(key)
		if p == nil {
			r.problem = fmt.Sprintf("parâmetro '%s' não existe em %s", key, action)
			parts = append(parts, key+" "+compactYAML(v))
			continue
		}
		parts = append(parts, paramSummary(p, v))
	}
	r.value = strings.Join(parts, " · ")
	return r
}

func paramSummary(p *config.Field, v *yaml.Node) string {
	switch p.Kind {
	case config.KindStringList:
		return fmt.Sprintf("%d %s", len(seqValues(v)), p.Key)
	case config.KindBool:
		if v.Value == "true" {
			return p.Key
		}
		return p.Key + " false"
	}
	if p.Key == "target" {
		return "→ " + v.Value
	}
	if p.Key == "message" {
		return fmt.Sprintf("%q", v.Value)
	}
	return p.Key + " " + v.Value
}

// unknownRows lista as chaves do mapa que o registro não conhece.
func unknownRows(node *yaml.Node, path config.NodePath, known func(string) bool) []row {
	var rows []row
	for _, k := range config.MapKeys(node, nil) {
		if known(k) {
			continue
		}
		rows = append(rows, row{
			kind:    rowUnknown,
			label:   k,
			value:   compactYAML(config.Lookup(node, config.NodePath{k})),
			problem: "chave não reconhecida pelo schema",
			help:    "Mantida como está no arquivo. O daemon a ignora.",
			path:    path.Child(k),
		})
	}
	return rows
}

func seqValues(n *yaml.Node) []string {
	if n == nil || n.Kind != yaml.SequenceNode {
		return nil
	}
	out := make([]string, 0, len(n.Content))
	for _, it := range n.Content {
		out = append(out, it.Value)
	}
	return out
}

// listSummary mostra a lista inteira quando curta e a contagem quando longa.
func listSummary(items []string) string {
	if len(items) == 0 {
		return "(vazia)"
	}
	joined := strings.Join(items, ", ")
	if len(items) <= 3 && len(joined) <= 40 {
		return joined
	}
	return fmt.Sprintf("%d itens", len(items))
}

// compactYAML serializa um nó numa linha, para valores que a tela não sabe
// exibir como campo.
func compactYAML(n *yaml.Node) string {
	if n == nil {
		return ""
	}
	if n.Kind == yaml.ScalarNode {
		return n.Value
	}
	out, err := yaml.Marshal(n)
	if err != nil {
		return "?"
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return strings.Join(lines, " ")
}

// sortedWarnings devolve os avisos com os do item selecionado primeiro.
func (d *document) sortedWarnings(selected config.NodePath) []warning {
	out := append([]warning(nil), d.warnings...)
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].touches(selected) && !out[j].touches(selected)
	})
	return out
}
