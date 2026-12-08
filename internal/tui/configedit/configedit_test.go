package configedit

import (
	"fmt"
	"github.com/charmbracelet/lipgloss"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// writeConfig grava body (com %[1]s = pasta temporária) e devolve o caminho.
func writeConfig(t *testing.T, body string) (path, dir string) {
	t.Helper()
	dir = t.TempDir()
	for _, sub := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	path = filepath.Join(dir, "config.yaml")
	content := fmt.Sprintf(body, filepath.ToSlash(dir))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, dir
}

const validBody = `version: 1
daemon:
  state_dir: "%[1]s/state"
  socket_path: "%[1]s/sock"
notifications:
  enabled: true
watchers:
  - name: "a"
    path: "%[1]s/a"
    pull_interval: "2m"
    pipelines: ["a-to-b"]
  - name: "b"
    path: "%[1]s/b"
    pipelines: ["b-to-a"]
pipelines:
  a-to-b:
    steps:
      - action: "mirror.sync"
        params:
          target: "%[1]s/b"
          only_on_local_changes: true
  b-to-a:
    steps:
      - action: "mirror.sync"
        params:
          target: "%[1]s/a"
  sobrando:
    steps:
      - action: "git.add"
`

func press(t *testing.T, m tea.Model, keys ...tea.KeyMsg) (tea.Model, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		m, cmd = m.Update(k)
	}
	return m, cmd
}

var (
	keyDown = tea.KeyMsg{Type: tea.KeyDown}
	keyTab  = tea.KeyMsg{Type: tea.KeyTab}
	keyEsc  = tea.KeyMsg{Type: tea.KeyEsc}
	keyR    = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")}
)

func navLabels(m Model) []string {
	var out []string
	for _, it := range m.nav {
		out = append(out, it.label)
	}
	return out
}

func TestNavigationListsSectionsWatchersAndPipelines(t *testing.T) {
	path, _ := writeConfig(t, validBody)
	m := New(path, Options{Standalone: true})
	if m.fatal != nil || m.doc.loadErr != nil {
		t.Fatalf("falha ao abrir: %v / %v", m.fatal, m.doc.loadErr)
	}
	got := strings.Join(navLabels(m), ",")
	want := "Daemon,Notificações,Watchers,a,b,+ novo watcher,Pipelines,a-to-b,b-to-a,sobrando,+ novo pipeline"
	if got != want {
		t.Fatalf("navegação = %s\n esperava %s", got, want)
	}
}

func TestWarningsMarkBothMirrorEndsAndUnusedPipeline(t *testing.T) {
	path, _ := writeConfig(t, validBody)
	m := New(path, Options{Standalone: true})
	for _, it := range m.nav {
		marked := m.doc.hasWarning(it.path)
		wantMarked := it.label == "a-to-b" || it.label == "b-to-a" || it.label == "sobrando" || it.label == "Pipelines"
		if marked != wantMarked {
			t.Errorf("%s: marcado=%v, esperava %v", it.label, marked, wantMarked)
		}
	}
	view := m.View()
	if !strings.Contains(view, "pipeline 'sobrando' não é usado") || !strings.Contains(view, "only_on_local_changes") {
		t.Errorf("rodapé sem os avisos:\n%s", view)
	}
}

func TestWatcherFormShowsValuesDefaultsAndPathBadge(t *testing.T) {
	path, _ := writeConfig(t, validBody)
	m := New(path, Options{Standalone: true})
	next, _ := press(t, m, keyDown, keyDown, keyDown) // Watchers → a
	m = next.(Model)
	if m.nav[m.navIdx].label != "a" {
		t.Fatalf("selecionado = %s", m.nav[m.navIdx].label)
	}

	byLabel := map[string]row{}
	for _, r := range m.rows {
		byLabel[r.label] = r
	}
	if r := byLabel["Pull interval"]; r.value != "2m" || r.isDefault {
		t.Errorf("pull_interval = %+v", r)
	}
	if r := byLabel["Debounce"]; r.value != "15s" || !r.isDefault {
		t.Errorf("debounce deveria mostrar o padrão: %+v", r)
	}
	if r := byLabel["Ativo"]; r.value != "[x]" || !r.isDefault {
		t.Errorf("enabled omitido deveria ser [x] (padrão): %+v", r)
	}
	// A pasta existe mas não é repositório Git.
	if r := byLabel["Caminho"]; r.badge != "⚠ sem Git" {
		t.Errorf("badge do caminho = %q", r.badge)
	}
}

func TestProblemsAreFlaggedPerRow(t *testing.T) {
	path, _ := writeConfig(t, `version: 1
watchers:
  - name: "a"
    path: "%[1]s/a"
    pull_interval: "10s"
    pipelines: ["fantasma"]
    extra: 1
pipelines:
  p:
    steps:
      - action: "nao.existe"
        params: {x: 1}
      - action: "git.push"
        params: {remote: "origin", forca: true}
`)
	m := New(path, Options{Standalone: true})
	if m.doc.loadErr == nil {
		t.Fatal("a configuração deveria reprovar na validação do daemon")
	}
	if !strings.Contains(m.View(), "✗ configuração inválida") {
		t.Errorf("erro de validação não aparece no rodapé:\n%s", m.View())
	}

	problems := func(rows []row) map[string]string {
		out := map[string]string{}
		for _, r := range rows {
			if r.problem != "" {
				out[r.label] = r.problem
			}
		}
		return out
	}

	w := problems(m.doc.rows(m.nav[3]))
	if !strings.Contains(w["Pull interval"], "curto demais") {
		t.Errorf("pull_interval: %q", w["Pull interval"])
	}
	if !strings.Contains(w["Pipelines"], "fantasma") {
		t.Errorf("pipelines: %q", w["Pipelines"])
	}
	if !strings.Contains(w["extra"], "não reconhecida") {
		t.Errorf("chave desconhecida: %q", w["extra"])
	}

	p := problems(m.doc.rows(m.nav[len(m.nav)-2]))
	if !strings.Contains(p["1  nao.existe"], "desconhecida") {
		t.Errorf("ação desconhecida: %v", p)
	}
	if !strings.Contains(p["2  git.push"], "'forca'") {
		t.Errorf("parâmetro desconhecido: %v", p)
	}
}

func TestSyntaxErrorIsShownAndEscQuitsStandalone(t *testing.T) {
	path, _ := writeConfig(t, "version: [1\n")
	m := New(path, Options{Standalone: true})
	if m.fatal == nil || !strings.Contains(m.View(), "sintaxe YAML inválida") {
		t.Fatalf("esperava erro de sintaxe na tela:\n%s", m.View())
	}
	_, cmd := press(t, m, keyEsc)
	if cmd == nil {
		t.Fatal("Esc deveria encerrar")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("Esc no modo avulso deveria devolver tea.Quit")
	}
}

func TestEscReturnsFromFormThenClosesEmbedded(t *testing.T) {
	path, _ := writeConfig(t, validBody)
	var m tea.Model = New(path, Options{})
	m, _ = press(t, m, keyTab)
	if m.(Model).focus != focusForm {
		t.Fatal("Tab deveria levar o foco ao formulário")
	}
	m, cmd := press(t, m, keyEsc)
	if m.(Model).focus != focusNav || cmd != nil {
		t.Fatal("primeiro Esc deveria só voltar à navegação")
	}
	_, cmd = press(t, m, keyEsc)
	if cmd == nil {
		t.Fatal("segundo Esc deveria fechar o modo")
	}
	if _, ok := cmd().(CloseMsg); !ok {
		t.Fatal("embutido, Esc deveria devolver CloseMsg")
	}
}

func TestReloadPicksUpChangesAndKeepsSelection(t *testing.T) {
	path, dir := writeConfig(t, validBody)
	var m tea.Model = New(path, Options{Standalone: true})
	m, _ = press(t, m, keyDown, keyDown, keyDown, keyDown) // watcher b
	if got := m.(Model).nav[m.(Model).navIdx].label; got != "b" {
		t.Fatalf("selecionado = %s", got)
	}

	changed := strings.Replace(fmt.Sprintf(validBody, filepath.ToSlash(dir)), `name: "a"`, `name: "a2"`, 1)
	if err := os.WriteFile(path, []byte(changed), 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ = press(t, m, keyR)
	got := m.(Model)
	if !strings.Contains(strings.Join(navLabels(got), ","), "a2") {
		t.Fatalf("mudança não relida: %v", navLabels(got))
	}
	if got.nav[got.navIdx].label != "b" {
		t.Fatalf("seleção perdida após reler: %s", got.nav[got.navIdx].label)
	}
}

func TestViewFitsWidth(t *testing.T) {
	path, _ := writeConfig(t, validBody)
	var m tea.Model = New(path, Options{Standalone: true})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	for i := 0; i < len(m.(Model).nav); i++ {
		m, _ = press(t, m, keyDown)
		for _, line := range strings.Split(m.View(), "\n") {
			if w := widthOf(line); w > 80 {
				t.Fatalf("linha com %d colunas (> 80): %q", w, line)
			}
		}
	}
}

func widthOf(s string) int { return lipgloss.Width(s) }
