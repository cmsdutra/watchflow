package configedit

import (
	"os"
	"strings"
	"testing"

	"github.com/watchflow/watchflow/internal/config"
	"github.com/watchflow/watchflow/internal/ipc"
)

var (
	keyShiftK = runes("K")
	keyShiftJ = runes("J")
)

func stepActions(m Model, pipeline string) []string {
	var out []string
	steps := config.Lookup(m.doc.doc, config.NodePath{"pipelines", pipeline, "steps"})
	if steps == nil {
		return nil
	}
	for _, s := range steps.Content {
		out = append(out, config.Lookup(s, config.NodePath{"action"}).Value)
	}
	return out
}

// focusStep seleciona o pipeline e a linha do passo de índice idx.
func focusStep(t *testing.T, m Model, pipeline string, idx int) Model {
	t.Helper()
	m = focusRow(t, m, pipeline, "")
	for i, r := range m.rows {
		if r.kind == rowStep && r.step == idx {
			m.rowIdx, m.focus = i, focusForm
			return m
		}
	}
	t.Fatalf("passo %d não encontrado em %s", idx, pipeline)
	return m
}

func TestCreateRenameAndDeletePipeline(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})

	// Criar
	m = focusRow(t, m, "+ novo pipeline", "")
	m.focus = focusNav
	m, _ = step(t, m, keyEnter)
	m = typeText(t, m, "com espaço")
	m, _ = step(t, m, keyEnter)
	if !strings.Contains(m.inputErr, "sem espaços") {
		t.Fatalf("nome com espaço deveria ser recusado: %q", m.inputErr)
	}
	m = typeText(t, m, "novo")
	m, _ = step(t, m, keyEnter)
	if got := strings.Join(stepActions(m, "novo"), ","); got != "git.check_locks,git.add,git.commit,git.safe_sync,git.push" {
		t.Fatalf("passos do pipeline novo = %s", got)
	}
	if m.nav[m.navIdx].label != "novo" {
		t.Fatalf("pipeline novo deveria ficar selecionado, está %s", m.nav[m.navIdx].label)
	}

	// Renomear um pipeline em uso atualiza a referência do watcher.
	m = focusRow(t, m, "a-to-b", "Nome")
	m, _ = step(t, m, keyEnter)
	m = typeText(t, m, "a-para-b")
	m, _ = step(t, m, keyEnter)
	if config.Lookup(m.doc.doc, config.NodePath{"pipelines", "a-para-b"}) == nil {
		t.Fatal("pipeline não renomeado")
	}
	if got := seqValues(config.Lookup(m.doc.doc, config.NodePath{"watchers", 0, "pipelines"})); strings.Join(got, ",") != "a-para-b" {
		t.Fatalf("referência do watcher não acompanhou: %v", got)
	}
	if m.doc.loadErr != nil {
		t.Fatalf("rascunho deveria continuar válido: %v", m.doc.loadErr)
	}

	// Remover um pipeline em uso é recusado; um sem uso, confirmado.
	m = focusRow(t, m, "a-para-b", "")
	m.focus = focusNav
	m, _ = step(t, m, runes("d"))
	if m.mode != modeBrowse || !strings.Contains(m.message, "é usado por a") {
		t.Fatalf("remoção de pipeline em uso deveria ser recusada: %q", m.message)
	}
	m = focusRow(t, m, "sobrando", "")
	m.focus = focusNav
	m, _ = step(t, m, runes("d"), runes("s"))
	if config.Lookup(m.doc.doc, config.NodePath{"pipelines", "sobrando"}) != nil {
		t.Fatal("pipeline sem uso deveria ter sido removido")
	}
}

func TestAddMoveAndDeleteSteps(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})

	// Adiciona git.commit (3º da lista de ações) depois do passo 1 de 'sobrando'.
	m = focusStep(t, m, "sobrando", 0)
	m, _ = step(t, m, runes("a"))
	if m.mode != modePicker {
		t.Fatal("a deveria abrir o seletor de ação")
	}
	m, _ = step(t, m, keyDown, keyDown, keyEnter)
	if got := strings.Join(stepActions(m, "sobrando"), ","); got != "git.add,git.commit" {
		t.Fatalf("passos = %s", got)
	}
	if m.stepView.String() != "pipelines.sobrando.steps[1]" {
		t.Fatalf("o passo novo deveria abrir; stepView = %s", m.stepView)
	}

	// Volta ao pipeline com Esc e sobe o passo com K.
	m, _ = step(t, m, keyEsc)
	if m.stepView != nil || m.rows[m.rowIdx].step != 1 {
		t.Fatal("Esc deveria voltar ao pipeline com o cursor no passo")
	}
	m, _ = step(t, m, keyShiftK)
	if got := strings.Join(stepActions(m, "sobrando"), ","); got != "git.commit,git.add" {
		t.Fatalf("depois de K: %s", got)
	}
	if m.rows[m.rowIdx].step != 0 {
		t.Error("o cursor deveria acompanhar o passo movido")
	}
	m, _ = step(t, m, keyShiftJ)
	if got := strings.Join(stepActions(m, "sobrando"), ","); got != "git.add,git.commit" {
		t.Fatalf("depois de J: %s", got)
	}

	m, _ = step(t, m, runes("d"), runes("s"))
	if got := strings.Join(stepActions(m, "sobrando"), ","); got != "git.add" {
		t.Fatalf("depois de remover: %s", got)
	}
}

func TestEditStepParams(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m = focusStep(t, m, "b-to-a", 0)
	m, _ = step(t, m, keyEnter)
	if m.stepView == nil || m.rows[0].kind != rowStepAction || m.rows[0].value != "mirror.sync" {
		t.Fatalf("⏎ deveria abrir o passo; rows[0] = %+v", m.rows[0])
	}

	// Escolha (direction) e booleano (only_on_local_changes) criam 'params'.
	byLabel := func(label string) int {
		for i, r := range m.rows {
			if r.label == label {
				return i
			}
		}
		t.Fatalf("linha %q não encontrada", label)
		return -1
	}
	m.rowIdx = byLabel("Direção")
	m, _ = step(t, m, keyRight)
	m.rowIdx = byLabel("Só com alteração local")
	m, _ = step(t, m, keySpace)

	params := config.NodePath{"pipelines", "b-to-a", "steps", 0, "params"}
	if v := value(m, params.Child("direction")); v != "push" {
		t.Errorf("direction = %q", v)
	}
	if v := value(m, params.Child("only_on_local_changes")); v != "true" {
		t.Errorf("only_on_local_changes = %q", v)
	}
}

func TestListEditor(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "a", "Ignore")
	m, _ = step(t, m, keyEnter)
	if m.mode != modeList || len(m.listItems()) != 0 {
		t.Fatalf("esperava editor de lista vazio; mode=%v itens=%v", m.mode, m.listItems())
	}

	add := func(m Model, s string) Model {
		m, _ = step(t, m, runes("a"))
		m = typeText(t, m, s)
		m, _ = step(t, m, keyEnter)
		return m
	}
	m = add(m, "**/*.tmp")
	m = add(m, ".git/**")
	m = add(m, "[quebrado")
	if m.mode != modeInput || !strings.Contains(m.inputErr, "glob inválido") {
		t.Fatalf("glob inválido deveria ser recusado: %q", m.inputErr)
	}
	m, _ = step(t, m, keyEsc)
	if m.mode != modeList {
		t.Fatal("Esc na caixa de texto deveria voltar à lista")
	}
	m = add(m, ".git/**")
	if !strings.Contains(m.inputErr, "já está na lista") {
		t.Fatalf("item repetido deveria ser recusado: %q", m.inputErr)
	}
	m, _ = step(t, m, keyEsc)

	path := config.NodePath{"watchers", 0, "ignore"}
	if got := strings.Join(seqValues(config.Lookup(m.doc.doc, path)), ","); got != "**/*.tmp,.git/**" {
		t.Fatalf("lista = %s", got)
	}

	// Editar, mover e remover.
	m, _ = step(t, m, keyEnter)
	m = typeText(t, m, ".obsidian/**")
	m, _ = step(t, m, keyEnter, keyShiftK)
	if got := strings.Join(seqValues(config.Lookup(m.doc.doc, path)), ","); got != ".obsidian/**,**/*.tmp" {
		t.Fatalf("depois de editar e mover: %s", got)
	}
	m, _ = step(t, m, runes("d"), runes("d"))
	if config.Lookup(m.doc.doc, path) != nil {
		t.Fatal("lista vazia deveria tirar a chave do arquivo")
	}
	m, _ = step(t, m, runes("u"))
	if len(seqValues(config.Lookup(m.doc.doc, path))) != 1 || m.mode != modeList {
		t.Fatal("u na lista deveria desfazer a última remoção e continuar na lista")
	}
	m, _ = step(t, m, keyEsc)
	if m.mode != modeBrowse {
		t.Fatal("Esc deveria fechar a lista")
	}
}

func TestCopyMirrorFiltersToPartner(t *testing.T) {
	path, _ := writeConfig(t, validBody)
	body, _ := os.ReadFile(path)
	withFilters := strings.Replace(string(body), "          only_on_local_changes: true\n",
		"          only_on_local_changes: true\n          include: [\"**/*.md\"]\n          exclude: [\".obsidian/**\"]\n", 1)
	if err := os.WriteFile(path, []byte(withFilters), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(path, Options{Standalone: true})

	m = focusStep(t, m, "a-to-b", 0)
	m, _ = step(t, m, keyEnter)
	idx := -1
	for i, r := range m.rows {
		if r.kind == rowMirrorPair {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatal("linha do par de espelho ausente")
	}
	m.rowIdx = idx
	m, _ = step(t, m, keyEnter)
	if m.mode != modeConfirm || !strings.Contains(m.confirmText, "b-to-a (passo 1)") {
		t.Fatalf("esperava confirmação citando a outra ponta: %q", m.confirmText)
	}
	m, _ = step(t, m, runes("s"))

	partner := config.NodePath{"pipelines", "b-to-a", "steps", 0, "params"}
	if got := seqValues(config.Lookup(m.doc.doc, partner.Child("include"))); strings.Join(got, ",") != "**/*.md" {
		t.Errorf("include copiado = %v", got)
	}
	if got := seqValues(config.Lookup(m.doc.doc, partner.Child("exclude"))); strings.Join(got, ",") != ".obsidian/**" {
		t.Errorf("exclude copiado = %v", got)
	}
	for _, w := range m.doc.warnings {
		if strings.Contains(w.text, "include") || strings.Contains(w.text, "exclude") {
			t.Errorf("aviso de par ainda cita filtros: %s", w.text)
		}
	}
}

func TestDescribeReloadIncludesPipelines(t *testing.T) {
	got := describeReload(&ipc.ReloadResponse{
		WatchersUpdated: []string{"a"}, PipelinesUpdated: []string{"sync"}, NotificationsChanged: true,
	})
	if got != "salvo e recarregado: watchers ~a; pipelines ~sync; notificações" {
		t.Fatalf("describeReload = %q", got)
	}
}

func TestViewFitsWidthInAllPipelineScreens(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m.width, m.height = 80, 20
	check := func(m Model, where string) {
		t.Helper()
		for _, line := range strings.Split(m.View(), "\n") {
			if w := widthOf(line); w > 80 {
				t.Fatalf("%s: linha com %d colunas: %q", where, w, line)
			}
		}
	}
	m = focusStep(t, m, "a-to-b", 0)
	check(m, "pipeline")
	m, _ = step(t, m, keyEnter)
	check(m, "passo")
	m, _ = step(t, m, keyEsc, runes("a"))
	check(m, "seletor")
	m, _ = step(t, m, keyEsc)
	m = focusRow(t, m, "a", "Ignore")
	m, _ = step(t, m, keyEnter, runes("a"))
	m = typeText(t, m, strings.Repeat("x", 100))
	check(m, "lista")
}
