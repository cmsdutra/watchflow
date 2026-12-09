package config

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func lintFixture(t *testing.T, body string) *Config {
	t.Helper()
	cfg, err := LoadBytes([]byte(body), false)
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	return cfg
}

func lintMessages(ws []LintWarning, kind LintKind) []string {
	var out []string
	for _, w := range ws {
		if w.Kind == kind {
			out = append(out, w.Message)
		}
	}
	return out
}

func TestLintUnusedPipeline(t *testing.T) {
	cfg := lintFixture(t, `
version: 1
watchers:
  - name: a
    path: /tmp/a
    pipelines: [usado]
pipelines:
  usado:
    steps: [{action: git.add}]
  sobrando:
    steps: [{action: git.add}]
`)
	ws := Lint(cfg)
	got := lintMessages(ws, LintUnusedPipeline)
	if len(got) != 1 || !strings.Contains(got[0], "'sobrando'") {
		t.Fatalf("avisos = %v", got)
	}
	if ws[0].Path.String() != "pipelines.sobrando" {
		t.Errorf("Path = %s", ws[0].Path)
	}
}

func TestLintImplicitDefaultPipelineIsUsed(t *testing.T) {
	cfg := lintFixture(t, `
version: 1
watchers:
  - name: a
    path: /tmp/a
`)
	if ws := Lint(cfg); len(ws) != 0 {
		t.Fatalf("avisos inesperados: %v", ws)
	}
}

func TestLintStepOrder(t *testing.T) {
	cfg := lintFixture(t, `
version: 1
watchers:
  - name: a
    path: /tmp/a
    pipelines: [p]
pipelines:
  p:
    steps:
      - action: git.add
      - action: git.check_locks
      - action: git.commit
      - action: git.push
      - action: git.safe_sync
`)
	got := lintMessages(Lint(cfg), LintStepOrder)
	if len(got) != 2 {
		t.Fatalf("esperava 2 avisos de ordem, veio %v", got)
	}
	if !strings.Contains(got[0], "git.add (passo 1) vem antes de git.check_locks (passo 2)") {
		t.Errorf("aviso 1 = %s", got[0])
	}
	if !strings.Contains(got[1], "git.push (passo 4) vem antes de git.safe_sync (passo 5)") {
		t.Errorf("aviso 2 = %s", got[1])
	}
}

func TestLintStepOrderIgnoresMissingSteps(t *testing.T) {
	cfg := lintFixture(t, `
version: 1
watchers:
  - name: a
    path: /tmp/a
    pipelines: [p]
pipelines:
  p:
    steps:
      - action: git.add
      - action: git.push
`)
	if got := lintMessages(Lint(cfg), LintStepOrder); len(got) != 0 {
		t.Fatalf("avisos inesperados: %v", got)
	}
}

// Par configurado como o README recomenda: mesmo state_file absoluto nas duas
// pontas, only_on_local_changes só no cofre principal e o manifesto em exclude
// numa das pontas. Nada disso é divergência (#19).
const mirrorPairTemplate = `
version: 1
watchers:
  - name: chaos
    path: %[1]s/chaos
    pipelines: [chaos-with-lite]
  - name: chaos-lite
    path: %[1]s/chaos-lite
    pipelines: [lite-with-chaos]
pipelines:
  chaos-with-lite:
    steps:
      - action: git.add
      - action: mirror.sync
        params:
          target: %[1]s/chaos-lite
          include: ["**/*.md", "**/*.base"]
          exclude: [".obsidian/**"]
          only_on_local_changes: true
          state_file: %[1]s/chaos-lite/.watchflow-mirror.json
  lite-with-chaos:
    steps:
      - action: mirror.sync
        params:
          target: %[1]s/chaos
          include: ["**/*.base", "**/*.md"]
          exclude: [".obsidian/**", ".watchflow-mirror.json"]
          delete: true
          state_file: %[1]s/chaos-lite/.watchflow-mirror.json
`

// mirrorPairFixture monta o par sob uma raiz absoluta também no Windows, onde
// "/tmp/..." não é absoluto e o state_file seria resolvido em relação ao destino.
func mirrorPairFixture(t *testing.T) (body, root string) {
	t.Helper()
	root = filepath.ToSlash(t.TempDir())
	return fmt.Sprintf(mirrorPairTemplate, root), root
}

func TestLintMirrorPairRecommendedSetupHasNoWarning(t *testing.T) {
	body, _ := mirrorPairFixture(t)
	cfg := lintFixture(t, body)
	if got := lintMessages(Lint(cfg), LintMirrorPair); len(got) != 0 {
		t.Fatalf("avisos inesperados: %v", got)
	}
}

func TestLintMirrorPairDivergence(t *testing.T) {
	fixture, _ := mirrorPairFixture(t)
	body := strings.Replace(fixture,
		`exclude: [".obsidian/**", ".watchflow-mirror.json"]`,
		`exclude: [".obsidian/**", ".watchflow-mirror.json", "**/*.tmp"]`, 1)
	cfg := lintFixture(t, body)
	ws := Lint(cfg)
	got := lintMessages(ws, LintMirrorPair)
	if len(got) != 1 {
		t.Fatalf("esperava 1 aviso de par, veio %v", got)
	}
	msg := got[0]
	for _, want := range []string{
		"chaos-with-lite (passo 2) ↔ lite-with-chaos (passo 1)",
		"exclude (só em lite-with-chaos: **/*.tmp)",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("aviso sem %q:\n%s", want, msg)
		}
	}
	// include tem os mesmos itens em outra ordem; delete explícito = padrão;
	// a entrada do manifesto e only_on_local_changes não contam.
	for _, unwanted := range []string{"include (", "delete (", "only_on_local_changes", ".watchflow-mirror.json", "state_file"} {
		if strings.Contains(msg, unwanted) {
			t.Errorf("aviso não deveria citar %s:\n%s", unwanted, msg)
		}
	}
	if ws[0].Path.String() != "pipelines.chaos-with-lite.steps[1]" {
		t.Errorf("Path = %s", ws[0].Path)
	}
	if len(ws[0].Related) != 1 || ws[0].Related[0].String() != "pipelines.lite-with-chaos.steps[0]" {
		t.Errorf("Related = %v", ws[0].Related)
	}
}

// Sem state_file, cada ponta usa o manifesto padrão dentro do próprio destino:
// dois manifestos para o mesmo par, o erro real que gera conflitos.
func TestLintMirrorPairDifferentStateFiles(t *testing.T) {
	fixture, root := mirrorPairFixture(t)
	body := strings.ReplaceAll(fixture, "          state_file: "+root+"/chaos-lite/.watchflow-mirror.json\n", "")
	got := lintMessages(Lint(lintFixture(t, body)), LintMirrorPair)
	if len(got) != 1 {
		t.Fatalf("esperava 1 aviso de par, veio %v", got)
	}
	want := "state_file (chaos-with-lite: " + filepath.FromSlash(root+"/chaos-lite/.watchflow-mirror.json") +
		", lite-with-chaos: " + filepath.FromSlash(root+"/chaos/.watchflow-mirror.json")
	if !strings.Contains(got[0], want) {
		t.Errorf("aviso sem %q:\n%s", want, got[0])
	}
	if strings.Contains(got[0], "exclude") {
		t.Errorf("a entrada do manifesto no exclude não deveria contar:\n%s", got[0])
	}
}

func TestLintMirrorOneWayIsNotAPair(t *testing.T) {
	cfg := lintFixture(t, `
version: 1
watchers:
  - name: chaos
    path: /tmp/chaos
    pipelines: [p]
pipelines:
  p:
    steps:
      - action: mirror.sync
        params:
          target: /tmp/elsewhere
          only_on_local_changes: true
`)
	if ws := Lint(cfg); len(ws) != 0 {
		t.Fatalf("avisos inesperados: %v", ws)
	}
}

func TestMirrorPartner(t *testing.T) {
	body, _ := mirrorPairFixture(t)
	cfg := lintFixture(t, body)
	got, ok := MirrorPartner(cfg, "chaos-with-lite", 1)
	if !ok || got.String() != "pipelines.lite-with-chaos.steps[0]" {
		t.Fatalf("parceiro = %v, %v", got, ok)
	}
	got, ok = MirrorPartner(cfg, "lite-with-chaos", 0)
	if !ok || got.String() != "pipelines.chaos-with-lite.steps[1]" {
		t.Fatalf("parceiro inverso = %v, %v", got, ok)
	}
	if _, ok := MirrorPartner(cfg, "chaos-with-lite", 0); ok {
		t.Error("git.add não tem parceiro de espelho")
	}
}
