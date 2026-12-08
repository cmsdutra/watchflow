package configedit

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/watchflow/watchflow/internal/config"
	"github.com/watchflow/watchflow/internal/ipc"
)

type fakeReloader struct {
	calls int
	res   *ipc.ReloadResponse
	err   error
}

func (f *fakeReloader) Reload(context.Context) (*ipc.ReloadResponse, error) {
	f.calls++
	return f.res, f.err
}

var (
	keyEnter = tea.KeyMsg{Type: tea.KeyEnter}
	keySpace = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")}
	keyRight = tea.KeyMsg{Type: tea.KeyRight}
	keyClear = tea.KeyMsg{Type: tea.KeyCtrlU}
)

func runes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

// step envia teclas e devolve o Model resultante e o último comando.
func step(t *testing.T, m Model, keys ...tea.KeyMsg) (Model, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	var next tea.Model = m
	for _, k := range keys {
		next, cmd = next.Update(k)
	}
	return next.(Model), cmd
}

func typeText(t *testing.T, m Model, s string) Model {
	t.Helper()
	m, _ = step(t, m, keyClear)
	for _, r := range s {
		m, _ = step(t, m, runes(string(r)))
	}
	return m
}

// focusRow seleciona o item de navegação label e a linha rowLabel.
func focusRow(t *testing.T, m Model, label, rowLabel string) Model {
	t.Helper()
	for i, it := range m.nav {
		if it.label != label {
			continue
		}
		m = m.selectItem(i)
		for j, r := range m.rows {
			if r.label == rowLabel {
				m.rowIdx = j
				m.focus = focusForm
				return m
			}
		}
		if rowLabel == "" {
			return m
		}
		t.Fatalf("linha %q não encontrada em %q", rowLabel, label)
	}
	t.Fatalf("item %q não encontrado na navegação", label)
	return m
}

func value(m Model, path config.NodePath) string {
	n := config.Lookup(m.doc.doc, path)
	if n == nil {
		return "<ausente>"
	}
	return n.Value
}

func openValid(t *testing.T, opts Options) (Model, string) {
	t.Helper()
	path, _ := writeConfig(t, validBody)
	return New(path, opts), path
}

func TestEditTextFieldMarksDirty(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "a", "Pull interval")
	m, _ = step(t, m, keyEnter)
	if m.mode != modeInput || m.input.Value() != "2m" {
		t.Fatalf("esperava caixa de texto com 2m; mode=%v valor=%q", m.mode, m.input.Value())
	}
	m = typeText(t, m, "1m")
	m, _ = step(t, m, keyEnter)

	if m.mode != modeBrowse || value(m, config.NodePath{"watchers", 0, "pull_interval"}) != "1m" {
		t.Fatalf("valor não gravado no rascunho: %s", value(m, config.NodePath{"watchers", 0, "pull_interval"}))
	}
	if !m.Dirty() || !strings.Contains(m.View(), "● modificado") {
		t.Error("rascunho alterado deveria aparecer como modificado")
	}
}

func TestInvalidInputStaysOpenWithError(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "a", "Pull interval")
	m, _ = step(t, m, keyEnter)
	m = typeText(t, m, "10s")
	m, _ = step(t, m, keyEnter)
	if m.mode != modeInput || !strings.Contains(m.inputErr, "curto demais") {
		t.Fatalf("esperava erro mantendo a edição; mode=%v err=%q", m.mode, m.inputErr)
	}
	if !strings.Contains(m.View(), "curto demais") {
		t.Error("erro da edição não aparece na tela")
	}
	m, _ = step(t, m, keyEsc)
	if m.mode != modeBrowse || m.Dirty() {
		t.Fatal("Esc deveria cancelar sem alterar o rascunho")
	}
}

func TestEmptyInputRestoresDefault(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "a", "Pull interval")
	m, _ = step(t, m, keyEnter)
	m = typeText(t, m, "")
	m, _ = step(t, m, keyEnter)
	if got := value(m, config.NodePath{"watchers", 0, "pull_interval"}); got != "<ausente>" {
		t.Fatalf("pull_interval deveria sair do arquivo, ficou %q", got)
	}
}

func TestToggleBoolAndUndo(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "a", "Ativo")
	m, _ = step(t, m, keySpace)
	if got := value(m, config.NodePath{"watchers", 0, "enabled"}); got != "false" {
		t.Fatalf("enabled = %q, esperava false (padrão era true)", got)
	}
	m, _ = step(t, m, runes("u"))
	if m.Dirty() {
		t.Fatal("u deveria desfazer a alteração")
	}
}

func TestCycleChoice(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "Daemon", "Nível de log")
	m, _ = step(t, m, keyRight)
	if got := value(m, config.NodePath{"daemon", "log_level"}); got != "warn" {
		t.Fatalf("log_level = %q, esperava warn (depois de info)", got)
	}
}

func TestResetToDefaultRefusesRequired(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "a", "Caminho")
	m, _ = step(t, m, runes("x"))
	if !m.messageErr || m.Dirty() {
		t.Fatal("campo obrigatório não pode voltar ao padrão")
	}
	m = focusRow(t, m, "a", "Pull interval")
	m, _ = step(t, m, runes("x"))
	if got := value(m, config.NodePath{"watchers", 0, "pull_interval"}); got != "<ausente>" {
		t.Fatalf("x deveria remover pull_interval, ficou %q", got)
	}
}

func TestPipelineChecklist(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "a", "Pipelines")
	m, _ = step(t, m, keyEnter)
	if m.mode != modeChecklist || len(m.checks) != 3 || !m.checks[0].on {
		t.Fatalf("lista de marcação inesperada: mode=%v %+v", m.mode, m.checks)
	}
	m, _ = step(t, m, keyDown, keyDown, keySpace, keyEnter)
	got := seqValues(config.Lookup(m.doc.doc, config.NodePath{"watchers", 0, "pipelines"}))
	if strings.Join(got, ",") != "a-to-b,sobrando" {
		t.Fatalf("pipelines = %v", got)
	}
}

func TestRenameToExistingNameIsRefused(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "a", "Nome")
	m, _ = step(t, m, keyEnter)
	m = typeText(t, m, "b")
	m, _ = step(t, m, keyEnter)
	if !strings.Contains(m.inputErr, "já existe") {
		t.Fatalf("esperava recusa de nome repetido, err=%q", m.inputErr)
	}
}

func TestCreateWatcher(t *testing.T) {
	m, path := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "+ novo watcher", "")
	m.focus = focusNav
	m, _ = step(t, m, keyEnter)
	if m.mode != modeInput || m.inputPurpose != inputNewWatcherName {
		t.Fatal("⏎ em '+ novo watcher' deveria pedir o nome")
	}
	m = typeText(t, m, "c")
	m, _ = step(t, m, keyEnter)
	m = typeText(t, m, strings.TrimSuffix(path, "config.yaml")+"a")
	m, _ = step(t, m, keyEnter)

	idx := config.FindSeqItemByKey(m.doc.doc, config.NodePath{"watchers"}, "name", "c")
	if idx != 2 {
		t.Fatalf("watcher novo não encontrado (idx=%d)", idx)
	}
	if m.nav[m.navIdx].label != "c" || m.focus != focusForm {
		t.Error("o watcher novo deveria ficar selecionado, com foco no formulário")
	}
	// Com três pipelines declarados não há escolha óbvia: a chave fica de fora.
	if got := value(m, config.NodePath{"watchers", idx, "pipelines"}); got != "<ausente>" {
		t.Errorf("pipelines deveria ficar omitido, ficou %q", got)
	}
	if len(seqValues(config.Lookup(m.doc.doc, config.NodePath{"watchers", idx, "ignore"}))) == 0 {
		t.Error("ignore deveria vir com os padrões")
	}
}

func TestDeleteWatcherAsksFirst(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "b", "")
	m.focus = focusNav
	m, _ = step(t, m, runes("d"))
	if m.mode != modeConfirm {
		t.Fatal("d deveria pedir confirmação")
	}
	m, _ = step(t, m, runes("n"))
	if m.Dirty() {
		t.Fatal("n não deveria remover")
	}
	m, _ = step(t, m, runes("d"), runes("s"))
	if config.FindSeqItemByKey(m.doc.doc, config.NodePath{"watchers"}, "name", "b") != -1 {
		t.Fatal("watcher b continua no rascunho")
	}
}

func TestSaveShowsDiffWritesBackupAndReloads(t *testing.T) {
	reloader := &fakeReloader{res: &ipc.ReloadResponse{Success: true, WatchersUpdated: []string{"a"}}}
	m, path := openValid(t, Options{Standalone: true, Reloader: reloader})
	original, _ := os.ReadFile(path)

	m = focusRow(t, m, "a", "Pull interval")
	m, _ = step(t, m, keyEnter)
	m = typeText(t, m, "1m")
	m, _ = step(t, m, keyEnter, runes("w"))
	if m.mode != modeDiff {
		t.Fatalf("w deveria mostrar o diff; mode=%v msg=%q", m.mode, m.message)
	}
	view := m.View()
	if !strings.Contains(view, `-     pull_interval: "2m"`) || !strings.Contains(view, `+     pull_interval: "1m"`) {
		t.Fatalf("diff inesperado:\n%s", view)
	}

	m, cmd := step(t, m, runes("s"))
	if cmd == nil {
		t.Fatal("salvar deveria disparar o reload")
	}
	saved, _ := os.ReadFile(path)
	if !strings.Contains(string(saved), `pull_interval: "1m"`) {
		t.Fatalf("arquivo não gravado:\n%s", saved)
	}
	if bak, _ := os.ReadFile(path + config.BackupSuffix); string(bak) != string(original) {
		t.Fatal(".bak deveria ter o conteúdo anterior")
	}
	if m.Dirty() {
		t.Fatal("depois de salvar o rascunho não deveria estar modificado")
	}

	next, _ := m.Update(cmd())
	m = next.(Model)
	if reloader.calls != 1 || !strings.Contains(m.message, "salvo e recarregado: watchers ~a") {
		t.Fatalf("reload não refletido: calls=%d msg=%q", reloader.calls, m.message)
	}
}

func TestSaveWithoutDaemonStillWrites(t *testing.T) {
	reloader := &fakeReloader{err: errors.New("connection refused")}
	m, path := openValid(t, Options{Standalone: true, Reloader: reloader})
	m = focusRow(t, m, "Notificações", "Em sucesso")
	m, cmd := step(t, m, keySpace, runes("w"), runes("s"))
	next, _ := m.Update(cmd())
	m = next.(Model)
	if !m.messageErr || !strings.Contains(m.message, "não foi recarregado") {
		t.Fatalf("mensagem = %q", m.message)
	}
	if saved, _ := os.ReadFile(path); !strings.Contains(string(saved), "on_success: true") {
		t.Fatalf("arquivo deveria ter sido gravado mesmo sem daemon:\n%s", saved)
	}
}

func TestSaveBlockedByValidationMovesCursor(t *testing.T) {
	m, path := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "b", "Max wait")
	m, _ = step(t, m, keyEnter)
	m = typeText(t, m, "5s") // menor que o debounce padrão (15s)
	m, _ = step(t, m, keyEnter)

	m = m.selectItem(0)
	m.focus = focusNav
	m, _ = step(t, m, runes("w"))
	if m.mode != modeBrowse || !strings.Contains(m.message, "não salvo") {
		t.Fatalf("esperava salvamento bloqueado; mode=%v msg=%q", m.mode, m.message)
	}
	if m.nav[m.navIdx].label != "b" || m.rows[m.rowIdx].label != "Max wait" || m.focus != focusForm {
		t.Fatalf("cursor deveria ir para b / Max wait, está em %s / %s",
			m.nav[m.navIdx].label, m.rows[m.rowIdx].label)
	}
	if saved, _ := os.ReadFile(path); strings.Contains(string(saved), `"5s"`) {
		t.Fatal("arquivo não deveria ter sido gravado")
	}
}

func TestSaveDetectsExternalChange(t *testing.T) {
	m, path := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "Notificações", "Em sucesso")
	m, _ = step(t, m, keySpace)

	disk, _ := os.ReadFile(path)
	external := strings.Replace(string(disk), "enabled: true", "enabled: false", 1)
	if err := os.WriteFile(path, []byte(external), 0o644); err != nil {
		t.Fatal(err)
	}

	m, _ = step(t, m, runes("w"))
	if m.mode != modeConflict {
		t.Fatalf("esperava aviso de conflito; mode=%v", m.mode)
	}
	m, _ = step(t, m, runes("r"))
	if m.Dirty() || value(m, config.NodePath{"notifications", "enabled"}) != "false" {
		t.Fatal("r deveria descartar o rascunho e reler o arquivo alterado")
	}
}

func TestQuitWithUnsavedChangesAsks(t *testing.T) {
	m, _ := openValid(t, Options{Standalone: true})
	m = focusRow(t, m, "Notificações", "Em sucesso")
	m, _ = step(t, m, keySpace)
	m, cmd := step(t, m, runes("q"))
	if m.mode != modeConfirm || cmd != nil {
		t.Fatal("q com alterações deveria pedir confirmação")
	}
	m, _ = step(t, m, runes("n"))
	if m.mode != modeBrowse || !m.Dirty() {
		t.Fatal("n deveria voltar mantendo o rascunho")
	}
	_, cmd = step(t, m, runes("q"), runes("s"))
	if cmd == nil {
		t.Fatal("confirmar deveria sair")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("esperava tea.Quit")
	}
}

func TestLineDiff(t *testing.T) {
	a := "a\nb\nc\nd\ne\nf\ng\n"
	b := "a\nb\nc\nD\ne\nf\ng\nh\n"
	d := lineDiff(a, b)
	var got []string
	for _, l := range d {
		got = append(got, string(l.op)+l.text)
	}
	want := "@linha 2, b, c,-d,+D, e, f, g,+h"
	if strings.Join(got, ",") != want {
		t.Fatalf("diff = %s\n esperava %s", strings.Join(got, ","), want)
	}
	if countHunks(d) != 1 {
		t.Errorf("countHunks = %d", countHunks(d))
	}
	if len(lineDiff("x\n", "x\n")) != 0 {
		t.Error("textos iguais não deveriam gerar diff")
	}
}

func TestLocateError(t *testing.T) {
	path, _ := writeConfig(t, validBody)
	d, err := loadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		msg, nav, row string
	}{
		{"configuração inválida: seção 'daemon' inválida: log_level 'x' inválido", "daemon", "daemon.log_level"},
		{"configuração inválida: seção 'watchers' inválida: watcher 'b': max_wait (5s) não pode ser menor que debounce (15s)", "watchers[1]", "watchers[1].max_wait"},
		{"configuração inválida: seção 'watchers' inválida: watcher 'a': referencia o pipeline inexistente 'x'", "watchers[0]", "watchers[0].pipelines"},
		{"configuração inválida: seção 'pipelines' inválida: pipeline 'b-to-a', step 1 (mirror.sync): parâmetro", "pipelines.b-to-a", "pipelines.b-to-a.steps[0]"},
		{"configuração inválida: seção 'watchers' inválida: watcher no índice 1: campo 'name' é obrigatório", "watchers[1]", "watchers[1].name"},
	}
	for _, c := range cases {
		nav, row := locateError(d, errors.New(c.msg))
		if nav.String() != c.nav || row.String() != c.row {
			t.Errorf("%s\n  → %s / %s, esperava %s / %s", c.msg, nav, row, c.nav, c.row)
		}
	}
}

func TestSaveChangesOnlyEditedLines(t *testing.T) {
	body := strings.Replace(validBody, "notifications:", "\nnotifications:", 1)
	body = strings.Replace(body, "  enabled: true\n", "  enabled: true      # alinhado\n", 1)
	path, _ := writeConfig(t, body)
	original, _ := os.ReadFile(path)
	m := New(path, Options{Standalone: true})

	m = focusRow(t, m, "a", "Pull interval")
	m, _ = step(t, m, keyEnter)
	m = typeText(t, m, "1m")
	m, _ = step(t, m, keyEnter, runes("w"))
	if strings.Contains(m.View(), "regravado pelo encoder") {
		t.Fatal("não deveria avisar de reformatação quando só a linha editada muda")
	}
	m, _ = step(t, m, runes("s"))

	saved, _ := os.ReadFile(path)
	want := strings.Replace(string(original), `pull_interval: "2m"`, `pull_interval: "1m"`, 1)
	if string(saved) != want {
		t.Fatalf("gravação mudou mais que a linha editada:\n%s", saved)
	}
	if m.Dirty() {
		t.Fatal("depois de salvar o rascunho não deveria estar modificado")
	}
}
