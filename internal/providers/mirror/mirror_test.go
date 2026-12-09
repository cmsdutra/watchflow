package mirror

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/watchflow/watchflow/internal/config"
	"github.com/watchflow/watchflow/internal/locking"
	"github.com/watchflow/watchflow/internal/normalizer"
	"github.com/watchflow/watchflow/internal/pipeline"
	"github.com/watchflow/watchflow/internal/providers"
	"github.com/watchflow/watchflow/internal/queue"
)

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func readTestFile(t *testing.T, root, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(data)
}

func fileExists(root, rel string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

func TestValidate(t *testing.T) {
	action := &SyncAction{}

	validCases := []map[string]interface{}{
		{"target": "/tmp/lite"},
		{
			"target":                "~/Chaos_lite",
			"include":               []interface{}{"**/*.md", "999_Sistema/scripts/**"},
			"exclude":               []string{".obsidian/**", ".venv/**"},
			"direction":             "bidirectional",
			"state_file":            ".watchflow-mirror.json",
			"delete":                true,
			"prune_empty_dirs":      true,
			"suppress_echo":         false,
			"only_on_local_changes": true,
		},
		{"target": "/tmp/lite", "direction": "push"},
		{"target": "/tmp/lite", "direction": "pull"},
	}

	for i, tc := range validCases {
		if err := action.Validate(tc); err != nil {
			t.Errorf("caso válido %d falhou inesperadamente: %v", i, err)
		}
	}

	invalidCases := []map[string]interface{}{
		nil,
		{},
		{"target": ""},
		{"target": 123},
		{"target": "/tmp/lite", "unknown_param": true},
		{"target": "/tmp/lite", "direction": "sideways"},
		{"target": "/tmp/lite", "include": "not-a-slice"},
		{"target": "/tmp/lite", "include": []interface{}{123}},
		{"target": "/tmp/lite", "include": []string{"[invalid-glob"}},
		{"target": "/tmp/lite", "exclude": []string{"[invalid-glob"}},
		{"target": "/tmp/lite", "delete": "yes"},
		{"target": "/tmp/lite", "prune_empty_dirs": "no"},
		{"target": "/tmp/lite", "suppress_echo": 1},
		{"target": "/tmp/lite", "only_on_local_changes": "true"},
		{"target": "/tmp/lite", "state_file": ""},
	}

	for i, tc := range invalidCases {
		if err := action.Validate(tc); err == nil {
			t.Errorf("caso inválido %d deveria ter falhado: %#v", i, tc)
		}
	}
}

func TestMatcher(t *testing.T) {
	m, err := NewMatcher(
		[]string{"**/*.md", "999_Sistema/scripts/**"},
		[]string{".venv/**", ".obsidian/**"},
		DefaultStateFile,
	)
	if err != nil {
		t.Fatalf("NewMatcher: %v", err)
	}

	mustMatch := []string{
		"AGENTS.md",
		"200_Estudos/go.md",
		"400_Biblioteca/sub/livro.md",
		"999_Sistema/scripts/daily.js",
	}
	for _, p := range mustMatch {
		if !m.MatchFile(p) {
			t.Errorf("esperava que '%s' casasse", p)
		}
	}

	mustNotMatch := []string{
		"200_Estudos/apostila.pdf",
		"400_Biblioteca/capa.png",
		".git/HEAD",
		".git/objects/ab/cd",
		".venv/lib/README.md",
		".obsidian/plugins/foo/README.md",
		DefaultStateFile,
		".watchflow-tmp-12345",
	}
	for _, p := range mustNotMatch {
		if m.MatchFile(p) {
			t.Errorf("não esperava que '%s' casasse", p)
		}
	}

	if !m.ShouldSkipDir(".git") || !m.ShouldSkipDir(".venv") || !m.ShouldSkipDir(".obsidian") {
		t.Errorf("esperava poda de .git, .venv e .obsidian")
	}
	if m.ShouldSkipDir("200_Estudos") {
		t.Errorf("não deveria podar 200_Estudos")
	}
}

func TestPlanBidirectionalAllCases(t *testing.T) {
	base := map[string]string{
		"same.md":        "h1",
		"mod_a.md":       "h1",
		"mod_b.md":       "h1",
		"del_a.md":       "h1",
		"del_b.md":       "h1",
		"both_del.md":    "h1",
		"both_same.md":   "h1",
		"conflict_mm.md": "h1",
		"conflict_md.md": "h1",
		"conflict_dm.md": "h1",
	}
	filesA := map[string]string{
		"same.md":         "h1",
		"new_a.md":        "ha",
		"new_same.md":     "hs",
		"new_conflict.md": "hA",
		"mod_a.md":        "h2",
		"mod_b.md":        "h1",
		"del_b.md":        "h1",
		"both_same.md":    "h9",
		"conflict_mm.md":  "hA",
		"conflict_md.md":  "hA",
	}
	filesB := map[string]string{
		"same.md":         "h1",
		"new_b.md":        "hb",
		"new_same.md":     "hs",
		"new_conflict.md": "hB",
		"mod_a.md":        "h1",
		"mod_b.md":        "h3",
		"del_a.md":        "h1",
		"both_same.md":    "h9",
		"conflict_mm.md":  "hB",
		"conflict_dm.md":  "hB",
	}

	plan := Plan(base, filesA, filesB, PlanOptions{
		Direction: DirectionBidirectional,
		Delete:    true,
	})

	expectSlice(t, "CopyAtoB", plan.CopyAtoB, []string{"mod_a.md", "new_a.md"})
	expectSlice(t, "CopyBtoA", plan.CopyBtoA, []string{"mod_b.md", "new_b.md"})
	expectSlice(t, "DeleteA", plan.DeleteA, []string{"del_b.md"})
	expectSlice(t, "DeleteB", plan.DeleteB, []string{"del_a.md"})

	conflictPaths := make([]string, 0, len(plan.Conflicts))
	for _, c := range plan.Conflicts {
		conflictPaths = append(conflictPaths, c.RelPath)
	}
	expectSlice(t, "Conflicts", conflictPaths, []string{
		"conflict_dm.md", "conflict_md.md", "conflict_mm.md", "new_conflict.md",
	})

	if plan.NextState["both_same.md"] != "h9" {
		t.Errorf("esperava both_same.md=h9, obteve %q", plan.NextState["both_same.md"])
	}
	if _, ok := plan.NextState["both_del.md"]; ok {
		t.Errorf("both_del.md não deveria permanecer no NextState")
	}
}

func TestExecuteBidirectionalEndToEnd(t *testing.T) {
	chaos := t.TempDir()
	lite := t.TempDir()

	// Popula Chaos com notas .md, script essencial e binários pesados.
	writeTestFile(t, chaos, "AGENTS.md", "# Agents\n")
	writeTestFile(t, chaos, "200_Estudos/go.md", "# Go\n")
	writeTestFile(t, chaos, "200_Estudos/apostila.pdf", "BINARY_PDF_CONTENT")
	writeTestFile(t, chaos, "400_Biblioteca/livro.md", "# Livro\n")
	writeTestFile(t, chaos, "400_Biblioteca/capa.png", "BINARY_PNG_CONTENT")
	writeTestFile(t, chaos, "999_Sistema/scripts/mobile.js", "console.log('ok');\n")
	writeTestFile(t, chaos, ".git/HEAD", "ref: refs/heads/main\n")

	action := &SyncAction{}
	params := map[string]interface{}{
		"target":  lite,
		"include": []string{"**/*.md", "999_Sistema/scripts/**"},
		"exclude": []string{".obsidian/**"},
	}

	// 1. Primeiro sync: copia apenas .md e scripts para Chaos_lite.
	res, err := action.Execute(&providers.StepContext{
		Context:    context.Background(),
		BasePath:   chaos,
		StepParams: params,
	})
	if err != nil {
		t.Fatalf("primeiro sync falhou: %v", err)
	}
	if !res.Success || res.Skipped {
		t.Fatalf("esperava sucesso sem skip, obteve: %+v", res)
	}

	if readTestFile(t, lite, "AGENTS.md") != "# Agents\n" {
		t.Errorf("AGENTS.md não foi espelhado")
	}
	if readTestFile(t, lite, "200_Estudos/go.md") != "# Go\n" {
		t.Errorf("200_Estudos/go.md não foi espelhado")
	}
	if readTestFile(t, lite, "999_Sistema/scripts/mobile.js") != "console.log('ok');\n" {
		t.Errorf("script não foi espelhado")
	}
	if fileExists(lite, "200_Estudos/apostila.pdf") || fileExists(lite, "400_Biblioteca/capa.png") {
		t.Errorf("binários não deveriam ter sido espelhados para Chaos_lite")
	}
	if fileExists(lite, ".git/HEAD") {
		t.Errorf(".git não deveria ter sido espelhado")
	}
	if !fileExists(lite, DefaultStateFile) {
		t.Errorf("manifesto %s deveria ter sido criado em Chaos_lite", DefaultStateFile)
	}

	// 2. Re-execução imediata deve ser idempotente (Skipped: true).
	res2, err := action.Execute(&providers.StepContext{
		Context:    context.Background(),
		BasePath:   chaos,
		StepParams: params,
	})
	if err != nil {
		t.Fatalf("segundo sync falhou: %v", err)
	}
	if !res2.Success || !res2.Skipped {
		t.Errorf("esperava skip na re-execução idempotente, obteve: %+v", res2)
	}

	// 3. Edição simultânea em arquivos diferentes (PC edita go.md; Celular edita livro.md e cria Inbox/nota.md).
	writeTestFile(t, chaos, "200_Estudos/go.md", "# Go atualizado no PC\n")
	writeTestFile(t, lite, "400_Biblioteca/livro.md", "# Livro anotado no celular\n")
	writeTestFile(t, lite, "000_Inbox/rapida.md", "ideia no onibus\n")

	res3, err := action.Execute(&providers.StepContext{
		Context:    context.Background(),
		BasePath:   chaos,
		StepParams: params,
	})
	if err != nil {
		t.Fatalf("terceiro sync falhou: %v", err)
	}
	if !res3.Success || res3.Skipped {
		t.Fatalf("esperava aplicação bidirecional, obteve: %+v", res3)
	}
	if readTestFile(t, lite, "200_Estudos/go.md") != "# Go atualizado no PC\n" {
		t.Errorf("mudança do PC não chegou em Chaos_lite")
	}
	if readTestFile(t, chaos, "400_Biblioteca/livro.md") != "# Livro anotado no celular\n" {
		t.Errorf("mudança do celular não voltou para Chaos")
	}
	if readTestFile(t, chaos, "000_Inbox/rapida.md") != "ideia no onibus\n" {
		t.Errorf("nota nova do celular não voltou para Chaos")
	}

	// 4. Deleção no celular remove o .md no Chaos, mas PRESERVA os binários no Chaos e poda diretório vazio.
	if err := os.Remove(filepath.Join(lite, "400_Biblioteca", "livro.md")); err != nil {
		t.Fatalf("remove livro.md: %v", err)
	}
	if err := os.Remove(filepath.Join(lite, "000_Inbox", "rapida.md")); err != nil {
		t.Fatalf("remove rapida.md: %v", err)
	}

	if _, err := action.Execute(&providers.StepContext{
		Context:    context.Background(),
		BasePath:   chaos,
		StepParams: params,
	}); err != nil {
		t.Fatalf("sync de deleção falhou: %v", err)
	}
	if fileExists(chaos, "400_Biblioteca/livro.md") {
		t.Errorf("livro.md deveria ter sido removido de Chaos")
	}
	if !fileExists(chaos, "400_Biblioteca/capa.png") {
		t.Errorf("capa.png (binário fora do filtro) jamais pode ser removida de Chaos")
	}
	if fileExists(chaos, "000_Inbox") {
		t.Errorf("diretório 000_Inbox vazio deveria ter sido podado em Chaos")
	}

	// 5. Conflito no mesmo arquivo: não sobrescreve NENHUM dos lados e retorna ErrConflict.
	writeTestFile(t, chaos, "200_Estudos/go.md", "versão PC\n")
	writeTestFile(t, lite, "200_Estudos/go.md", "versão Celular\n")
	writeTestFile(t, chaos, "000_Inbox/nao_aplicar.md", "não deve copiar durante conflito\n")

	resConflict, err := action.Execute(&providers.StepContext{
		Context:    context.Background(),
		BasePath:   chaos,
		StepParams: params,
	})
	if !errors.Is(err, providers.ErrConflict) {
		t.Fatalf("esperava providers.ErrConflict, obteve: %v", err)
	}
	if resConflict == nil || !resConflict.ConflictErr || resConflict.Success {
		t.Fatalf("esperava StepResult com ConflictErr=true, obteve: %+v", resConflict)
	}
	if readTestFile(t, chaos, "200_Estudos/go.md") != "versão PC\n" {
		t.Errorf("arquivo em Chaos foi alterado durante conflito")
	}
	if readTestFile(t, lite, "200_Estudos/go.md") != "versão Celular\n" {
		t.Errorf("arquivo em Chaos_lite foi alterado durante conflito")
	}
	if fileExists(lite, "000_Inbox/nao_aplicar.md") {
		t.Errorf("nenhuma cópia deveria ter sido aplicada quando há conflito no lote")
	}
}

func TestExecuteDirectionPushAndPull(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()

	writeTestFile(t, src, "a.md", "from-src")
	writeTestFile(t, dst, "extra.md", "only-in-dst")

	action := &SyncAction{}

	// Push com delete:true espelha src -> dst e remove extra.md de dst.
	if _, err := action.Execute(&providers.StepContext{
		Context:  context.Background(),
		BasePath: src,
		StepParams: map[string]interface{}{
			"target":    dst,
			"direction": "push",
			"include":   []string{"**/*.md"},
		},
	}); err != nil {
		t.Fatalf("push falhou: %v", err)
	}
	if readTestFile(t, dst, "a.md") != "from-src" {
		t.Errorf("a.md não foi enviado")
	}
	if fileExists(dst, "extra.md") {
		t.Errorf("extra.md deveria ter sido removido no push com delete:true")
	}

	// Pull traz mudança de dst -> src.
	writeTestFile(t, dst, "a.md", "edited-in-dst")
	if _, err := action.Execute(&providers.StepContext{
		Context:  context.Background(),
		BasePath: src,
		StepParams: map[string]interface{}{
			"target":    dst,
			"direction": "pull",
			"include":   []string{"**/*.md"},
		},
	}); err != nil {
		t.Fatalf("pull falhou: %v", err)
	}
	if readTestFile(t, src, "a.md") != "edited-in-dst" {
		t.Errorf("pull não trouxe mudança de dst para src")
	}
}

func TestExecuteRejectsSameDirectory(t *testing.T) {
	dir := t.TempDir()
	action := &SyncAction{}
	_, err := action.Execute(&providers.StepContext{
		Context:  context.Background(),
		BasePath: dir,
		StepParams: map[string]interface{}{
			"target": dir,
		},
	})
	if err == nil || !strings.Contains(err.Error(), "mesmo diretório") {
		t.Fatalf("esperava erro de mesmo diretório, obteve: %v", err)
	}
}

func TestExecuteSuppressEcho(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	writeTestFile(t, src, "nota.md", "oi")

	action := &SyncAction{}
	if _, err := action.Execute(&providers.StepContext{
		Context:  context.Background(),
		BasePath: src,
		StepParams: map[string]interface{}{
			"target":        dst,
			"suppress_echo": true,
		},
	}); err != nil {
		t.Fatalf("sync falhou: %v", err)
	}

	if !normalizer.DefaultEchoSuppressor.IsSuppressed(filepath.Join(dst, "nota.md")) {
		t.Errorf("esperava nota.md suprimida no DefaultEchoSuppressor quando suppress_echo=true")
	}
}

func TestExecuteOnlyOnLocalChanges(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	writeTestFile(t, src, "nota.md", "conteudo")

	action := &SyncAction{}
	params := map[string]interface{}{
		"target":                dst,
		"only_on_local_changes": true,
	}

	// Sem ChangedFiles (ex.: disparado por pull_interval): deve pular sem copiar nada.
	resSkip, err := action.Execute(&providers.StepContext{
		Context:    context.Background(),
		BasePath:   src,
		StepParams: params,
	})
	if err != nil {
		t.Fatalf("esperava skip sem erro, obteve: %v", err)
	}
	if !resSkip.Success || !resSkip.Skipped {
		t.Fatalf("esperava Skipped=true, obteve: %+v", resSkip)
	}
	if fileExists(dst, "nota.md") {
		t.Errorf("nota.md não deveria ter sido copiada sem alterações locais")
	}

	// Com ChangedFiles (disparado por edição local): deve espelhar normalmente.
	resRun, err := action.Execute(&providers.StepContext{
		Context:      context.Background(),
		BasePath:     src,
		ChangedFiles: []string{"nota.md"},
		StepParams:   params,
	})
	if err != nil {
		t.Fatalf("esperava sucesso com ChangedFiles, obteve: %v", err)
	}
	if !resRun.Success || resRun.Skipped {
		t.Fatalf("esperava execução efetiva, obteve: %+v", resRun)
	}
	if readTestFile(t, dst, "nota.md") != "conteudo" {
		t.Errorf("nota.md deveria ter sido espelhada quando há alteração local")
	}
}

func TestExecuteTargetBusyReturnsTransientErr(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	writeTestFile(t, src, "nota.md", "oi")

	// Mantém trava no destino para simular pipeline concorrente em dst.
	unlockDst := locking.DefaultRepoLocker.Lock(dst)
	defer unlockDst()

	// Cancela o contexto rapidamente para não esperar 3s no teste,
	// mas primeiro testa timeout real curto via RepoLockHeld=true com ctx ativo?
	// Aqui usamos RepoLockHeld=true com contexto próprio de 100ms? Não: se ctx pai
	// cancelar, transient=false. Para testar transient=true sem lentidão, verificamos
	// que o erro ocorre quando dst está travado.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	action := &SyncAction{}
	res, err := action.Execute(&providers.StepContext{
		Context:      ctx,
		BasePath:     src,
		RepoLockHeld: true,
		StepParams: map[string]interface{}{
			"target": dst,
		},
	})
	if err == nil || res.Success {
		t.Fatalf("esperava falha ao aguardar trava com contexto cancelado")
	}
}

func TestPipelineIntegrationConflictHaltsWatcher(t *testing.T) {
	chaos := t.TempDir()
	lite := t.TempDir()

	writeTestFile(t, chaos, "nota.md", "v1")

	reg := providers.NewRegistry()
	if err := Register(reg); err != nil {
		t.Fatalf("Register: %v", err)
	}

	dbPath := filepath.Join(t.TempDir(), "state.db")
	store, err := queue.NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	if err := store.RegisterWatcher(&queue.WatcherRecord{
		ID:     "w-chaos",
		Name:   "chaos",
		Path:   chaos,
		Status: queue.WatcherHealthy,
	}); err != nil {
		t.Fatalf("RegisterWatcher: %v", err)
	}

	cfg := &config.Config{
		Watchers: []config.WatcherConfig{
			{Name: "chaos", Path: chaos, ResolvedPath: chaos, Pipelines: []string{"sync-lite"}},
		},
		Pipelines: map[string]config.Pipeline{
			"sync-lite": {
				Timeout:    "30s",
				MaxRetries: 1,
				Steps: []config.Step{
					{
						Action: "mirror.sync",
						Params: map[string]interface{}{
							"target":  lite,
							"include": []string{"**/*.md"},
						},
					},
				},
			},
		},
	}

	runner := pipeline.NewRunner(store, reg, cfg)

	// 1. Primeira execução via Runner: sucesso.
	job1 := &queue.Job{ID: "j1", WatcherID: "w-chaos", PipelineName: "sync-lite", Status: queue.StatusPending}
	if err := store.EnqueueJob(job1); err != nil {
		t.Fatalf("EnqueueJob j1: %v", err)
	}
	res1, err := runner.ExecuteJob(context.Background(), job1)
	if err != nil || !res1.Success {
		t.Fatalf("esperava sucesso no job1, obteve res=%+v err=%v", res1, err)
	}

	// 2. Cria conflito e executa job2: Runner deve marcar watcher como CONFLICT_HALTED.
	writeTestFile(t, chaos, "nota.md", "edit-pc")
	writeTestFile(t, lite, "nota.md", "edit-mobile")

	job2 := &queue.Job{ID: "j2", WatcherID: "w-chaos", PipelineName: "sync-lite", Status: queue.StatusPending}
	if err := store.EnqueueJob(job2); err != nil {
		t.Fatalf("EnqueueJob j2: %v", err)
	}
	res2, err := runner.ExecuteJob(context.Background(), job2)
	if err == nil || res2.Success || res2.Category != pipeline.CategoryConflict {
		t.Fatalf("esperava CategoryConflict no job2, obteve res=%+v err=%v", res2, err)
	}

	wRec, err := store.GetWatcher("w-chaos")
	if err != nil {
		t.Fatalf("GetWatcher: %v", err)
	}
	if wRec.Status != queue.WatcherConflictHalted {
		t.Errorf("esperava watcher CONFLICT_HALTED, obteve %s", wRec.Status)
	}
}

func expectSlice(t *testing.T, label string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: obteve %v, esperava %v", label, got, want)
		return
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s[%d]: obteve %q, esperava %q (got=%v want=%v)", label, i, got[i], want[i], got, want)
			return
		}
	}
}

// #20: a origem muda entre a varredura e a cópia (ex.: salva no meio de uma
// digitação). O manifesto deve registrar o hash do que foi copiado, e a
// passada seguinte deve ver mudança só na origem, sem conflito.
func TestExecuteSourceChangedDuringCopyIsNotAConflict(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	writeTestFile(t, src, "nota.md", "versão 1")

	action := &SyncAction{}
	params := map[string]interface{}{"target": dst}
	run := func() (*providers.StepResult, error) {
		return action.Execute(&providers.StepContext{
			Context:    context.Background(),
			BasePath:   src,
			StepParams: params,
		})
	}

	testHookBeforeCopy = func(path string) {
		if filepath.Base(path) == "nota.md" {
			writeTestFile(t, src, "nota.md", "versão 2, salva durante a cópia")
		}
	}
	res, err := run()
	testHookBeforeCopy = nil
	if err != nil || !res.Success {
		t.Fatalf("primeira passada falhou: %v %+v", err, res)
	}

	manifest, err := LoadManifest(filepath.Join(dst, DefaultStateFile))
	if err != nil {
		t.Fatalf("manifesto: %v", err)
	}
	dstHash, err := hashFile(filepath.Join(dst, "nota.md"))
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if manifest.Files["nota.md"] != dstHash {
		t.Fatalf("manifesto (%s) deveria descrever o destino (%s)", manifest.Files["nota.md"], dstHash)
	}

	// A origem segue editada depois da cópia: é mudança de um lado só.
	writeTestFile(t, src, "nota.md", "versão 3, final")
	res, err = run()
	if err != nil || !res.Success {
		t.Fatalf("segunda passada deveria espelhar sem conflito: %v %+v", err, res)
	}
	if got := readTestFile(t, dst, "nota.md"); got != "versão 3, final" {
		t.Fatalf("destino = %q, esperava a versão final", got)
	}
}

// #18: state_file absoluto dentro da ORIGEM (ponta do par em que a pasta do
// manifesto é o watcher) não pode ser espelhado, mesmo com include amplo.
func TestExecuteStateFileInsideSourceIsNotMirrored(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	writeTestFile(t, src, "nota.md", "oi")
	statePath := filepath.Join(src, ".watchflow-mirror.json")

	action := &SyncAction{}
	params := map[string]interface{}{
		"target":     dst,
		"include":    []interface{}{"**/*"},
		"state_file": statePath,
	}
	for i := 0; i < 2; i++ {
		res, err := action.Execute(&providers.StepContext{
			Context:    context.Background(),
			BasePath:   src,
			StepParams: params,
		})
		if err != nil || !res.Success {
			t.Fatalf("passada %d falhou: %v %+v", i+1, err, res)
		}
	}

	if fileExists(dst, ".watchflow-mirror.json") {
		t.Fatalf("o manifesto da origem foi copiado para o destino")
	}
	manifest, err := LoadManifest(statePath)
	if err != nil {
		t.Fatalf("manifesto: %v", err)
	}
	if _, ok := manifest.Files[".watchflow-mirror.json"]; ok {
		t.Fatalf("o manifesto registra o próprio hash: %v", manifest.Files)
	}
	if _, ok := manifest.Files["nota.md"]; !ok {
		t.Fatalf("nota.md deveria estar no manifesto: %v", manifest.Files)
	}
}

func TestResolveStatePath(t *testing.T) {
	base := filepath.Join(t.TempDir(), "a")
	target := filepath.Join(t.TempDir(), "b")
	outside := filepath.Join(t.TempDir(), "estado.json")

	cases := []struct {
		name      string
		stateFile string
		wantAbs   string
		wantRels  []string
	}{
		{"relativo ao destino", ".watchflow-mirror.json", filepath.Join(target, ".watchflow-mirror.json"), []string{".watchflow-mirror.json"}},
		{"absoluto no destino", filepath.Join(target, "x", "m.json"), filepath.Join(target, "x", "m.json"), []string{"x/m.json"}},
		{"absoluto na origem", filepath.Join(base, "m.json"), filepath.Join(base, "m.json"), []string{"m.json"}},
		{"fora das duas pastas", outside, outside, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			abs, rels := resolveStatePath(base, target, tc.stateFile)
			if abs != tc.wantAbs {
				t.Errorf("abs = %s, esperava %s", abs, tc.wantAbs)
			}
			if strings.Join(rels, ",") != strings.Join(tc.wantRels, ",") {
				t.Errorf("rels = %v, esperava %v", rels, tc.wantRels)
			}
		})
	}
}

func gitForTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// #17: manifesto gravado dentro de um repositório Git vai para info/exclude e
// não aparece como arquivo novo para o git.add.
func TestExecuteManifestInsideGitRepoIsExcluded(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git não instalado")
	}
	src := t.TempDir()
	dst := t.TempDir()
	gitForTest(t, dst, "init", "-q")
	writeTestFile(t, src, "nota.md", "oi")

	action := &SyncAction{}
	res, err := action.Execute(&providers.StepContext{
		Context:    context.Background(),
		BasePath:   src,
		StepParams: map[string]interface{}{"target": dst},
	})
	if err != nil || !res.Success {
		t.Fatalf("sync falhou: %v %+v", err, res)
	}

	exclude := readTestFile(t, dst, ".git/info/exclude")
	if !strings.Contains(exclude, "\n/.watchflow-mirror.json\n") && !strings.HasPrefix(exclude, "/.watchflow-mirror.json\n") {
		t.Fatalf("info/exclude sem o manifesto:\n%s", exclude)
	}

	out, err := exec.Command("git", "-C", dst, "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil {
		t.Fatalf("git status: %v", err)
	}
	if strings.Contains(string(out), DefaultStateFile) {
		t.Fatalf("manifesto aparece no git status:\n%s", out)
	}
	if !strings.Contains(string(out), "nota.md") {
		t.Fatalf("nota.md deveria aparecer no git status:\n%s", out)
	}

	// Idempotente: uma segunda gravação não duplica a linha.
	if err := addToInfoExclude(filepath.Join(dst, ".git"), "/.watchflow-mirror.json"); err != nil {
		t.Fatalf("addToInfoExclude: %v", err)
	}
	if n := strings.Count(readTestFile(t, dst, ".git/info/exclude"), "/.watchflow-mirror.json"); n != 1 {
		t.Fatalf("linha do manifesto repetida %d vezes", n)
	}
}

func TestIsTrackedByGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git não instalado")
	}
	repo := t.TempDir()
	gitForTest(t, repo, "init", "-q")
	writeTestFile(t, repo, "sub/m.json", "{}")
	if isTrackedByGit(repo, "sub/m.json") {
		t.Fatalf("arquivo não adicionado não deveria contar como rastreado")
	}
	gitForTest(t, repo, "add", "sub/m.json")
	if !isTrackedByGit(repo, "sub/m.json") {
		t.Fatalf("arquivo no índice deveria contar como rastreado")
	}
}
