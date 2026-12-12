package integration_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/watchflow/watchflow/internal/config"
	"github.com/watchflow/watchflow/internal/pipeline"
	"github.com/watchflow/watchflow/internal/providers"
	gitprovider "github.com/watchflow/watchflow/internal/providers/git"
	mirrorprovider "github.com/watchflow/watchflow/internal/providers/mirror"
	"github.com/watchflow/watchflow/internal/queue"
	"github.com/watchflow/watchflow/tests/testutil"
)

// TestMirror_HomeWorkMobileFullTopology simula a topologia real de uso com dois
// repositórios Git independentes:
//   - chaosRemote: cofre completo dos PCs (Casa e Trabalho), com notas .md, scripts e binários pesados.
//   - liteRemote: cofre leve do celular, contendo apenas notas .md e scripts essenciais.
//
// O manifesto .watchflow-mirror.json é estado local de cada PC: fica em
// .git/info/exclude e não viaja pelo Git (#17). Cada PC monta o seu na primeira
// sincronização, feita com os dois cofres em dia.
//
// O cenário valida:
//  1. Espelhamento seletivo inicial no PC Casa (binários ficam de fora do celular)
//     e primeira sincronização do PC Trabalho.
//  2. Edição, criação e deleção feitas no Celular convergindo no PC Trabalho sem tocar nos binários.
//  3. Edição e novo binário no PC Trabalho convergindo no PC Casa e (só o .md) no Celular.
//  4. Conflito real no mesmo .md entre Celular e PC Casa levando o watcher a CONFLICT_HALTED
//     sem sobrescrever nenhum dos lados.
func TestMirror_HomeWorkMobileFullTopology(t *testing.T) {
	// 1. Remotos centrais bare (equivalentes a chaos.git e chaos-lite.git).
	chaosRemote := testutil.NewBareRepo(t)
	liteRemote := testutil.NewBareRepo(t)

	// 2. Inicializa PC Casa (Chaos + Chaos_lite) e publica estado inicial nos remotos.
	homeChaos := testutil.NewGitSandbox(t)
	homeChaos.WriteFile("200_Estudos/go.md", "# Go\nversão inicial\n")
	homeChaos.WriteFile("200_Estudos/apostila.pdf", "BINARY_PDF_668MB")
	homeChaos.WriteFile("400_Biblioteca/livro.md", "# Livro\nresumo inicial\n")
	homeChaos.WriteFile("400_Biblioteca/capa.png", "BINARY_PNG_101MB")
	homeChaos.WriteFile("999_Sistema/scripts/mobile.js", "export const ok = true;\n")
	homeChaos.CommitAll("initial chaos")
	homeChaos.MustRunGit("remote", "add", "origin", chaosRemote)
	homeChaos.MustRunGit("push", "-u", "origin", "main")

	homeLite := testutil.NewGitSandbox(t)
	homeLite.WriteFile(".gitkeep", "")
	homeLite.CommitAll("initial lite")
	homeLite.MustRunGit("remote", "add", "origin", liteRemote)
	homeLite.MustRunGit("push", "-u", "origin", "main")

	// 3. Inicializa PC Trabalho (clona ambos os remotos) e Celular (clona apenas liteRemote).
	workChaos := testutil.CloneRepo(t, chaosRemote)
	workLite := testutil.CloneRepo(t, liteRemote)
	mobile := testutil.CloneRepo(t, liteRemote)

	homeNode := newMirrorTestNode(t, "home", homeChaos.RootDir, homeLite.RootDir)
	workNode := newMirrorTestNode(t, "work", workChaos.RootDir, workLite.RootDir)

	// -------------------------------------------------------------------------
	// Etapa 1: PC Casa sincroniza Chaos -> espelha para Chaos_lite -> sobe para liteRemote.
	// -------------------------------------------------------------------------
	homeNode.mustRun(t, "chaos", "chaos-sync")
	homeNode.mustRun(t, "lite", "lite-sync")

	mobile.MustRunGit("pull", "--ff-only", "origin", "main")
	if got := mobile.ReadFile("200_Estudos/go.md"); got != "# Go\nversão inicial\n" {
		t.Fatalf("celular não recebeu go.md: %q", got)
	}
	if got := mobile.ReadFile("999_Sistema/scripts/mobile.js"); got != "export const ok = true;\n" {
		t.Fatalf("celular não recebeu script essencial: %q", got)
	}
	if pathExists(mobile.RootDir, "200_Estudos/apostila.pdf") || pathExists(mobile.RootDir, "400_Biblioteca/capa.png") {
		t.Fatalf("binários pesados não deveriam existir no repositório do celular")
	}
	if pathExists(mobile.RootDir, mirrorprovider.DefaultStateFile) {
		t.Fatalf("manifesto %s não deveria viajar via Git no repo lite", mirrorprovider.DefaultStateFile)
	}

	// PC Trabalho entra no par com os dois cofres em dia e monta o próprio manifesto.
	workNode.mustRun(t, "lite", "lite-sync")
	workNode.mustRun(t, "chaos", "chaos-sync")
	if !pathExists(workLite.RootDir, mirrorprovider.DefaultStateFile) {
		t.Fatalf("PC Trabalho deveria ter montado o próprio manifesto")
	}
	if out := workLite.MustRunGit("status", "--porcelain", "--untracked-files=all"); strings.Contains(out, mirrorprovider.DefaultStateFile) {
		t.Fatalf("manifesto do PC Trabalho aparece no git status:\n%s", out)
	}

	// -------------------------------------------------------------------------
	// Etapa 2: Usuário edita no Celular (fora de casa) e depois abre o PC Trabalho.
	// -------------------------------------------------------------------------
	mobile.WriteFile("200_Estudos/go.md", "# Go\neditado no celular\n")
	mobile.WriteFile("000_Inbox/ideia.md", "captura rápida no celular\n")
	mobile.RemoveFile("400_Biblioteca/livro.md")
	mobile.CommitAll("mobile edits")
	mobile.MustRunGit("push", "origin", "main")

	// PC Trabalho puxa liteRemote primeiro (recebe edições do celular), depois
	// sincroniza workChaos (espelha bidirecionalmente com workLite, usando o
	// manifesto local como base, e sobe para chaosRemote).
	workNode.mustRun(t, "lite", "lite-sync")
	workNode.mustRun(t, "chaos", "chaos-sync")
	workNode.mustRun(t, "chaos", "chaos-git-only")
	workNode.mustRun(t, "lite", "lite-sync")

	if got := workChaos.ReadFile("200_Estudos/go.md"); got != "# Go\neditado no celular\n" {
		t.Fatalf("PC Trabalho não recebeu edição do celular em go.md: %q", got)
	}
	if got := workChaos.ReadFile("000_Inbox/ideia.md"); got != "captura rápida no celular\n" {
		t.Fatalf("PC Trabalho não recebeu 000_Inbox/ideia.md do celular: %q", got)
	}
	if pathExists(workChaos.RootDir, "400_Biblioteca/livro.md") {
		t.Fatalf("deleção de livro.md no celular não propagou para workChaos")
	}
	if !pathExists(workChaos.RootDir, "400_Biblioteca/capa.png") || !pathExists(workChaos.RootDir, "200_Estudos/apostila.pdf") {
		t.Fatalf("binários de workChaos deveriam permanecer intactos após deleção de .md no celular")
	}

	// -------------------------------------------------------------------------
	// Etapa 3: PC Trabalho edita nota e adiciona novo PDF; PC Casa e Celular convergem.
	// -------------------------------------------------------------------------
	workChaos.WriteFile("200_Estudos/go.md", "# Go\neditado no trabalho\n")
	workChaos.WriteFile("200_Estudos/slides.pdf", "BINARY_SLIDES_NEW")
	workNode.mustRun(t, "chaos", "chaos-sync")
	workNode.mustRun(t, "lite", "lite-sync")

	// PC Casa acorda e sincroniza.
	homeNode.mustRun(t, "lite", "lite-sync")
	homeNode.mustRun(t, "chaos", "chaos-sync")

	if got := homeChaos.ReadFile("200_Estudos/go.md"); got != "# Go\neditado no trabalho\n" {
		t.Fatalf("PC Casa não recebeu edição do trabalho: %q", got)
	}
	if got := homeChaos.ReadFile("000_Inbox/ideia.md"); got != "captura rápida no celular\n" {
		t.Fatalf("PC Casa não recebeu nota criada no celular: %q", got)
	}
	if !pathExists(homeChaos.RootDir, "200_Estudos/slides.pdf") {
		t.Fatalf("PC Casa não recebeu slides.pdf criado no trabalho")
	}
	if pathExists(homeChaos.RootDir, "400_Biblioteca/livro.md") {
		t.Fatalf("livro.md deveria estar removido no PC Casa")
	}

	// Celular puxa liteRemote: recebe edição do trabalho em go.md, mas NÃO recebe slides.pdf.
	mobile.MustRunGit("pull", "--ff-only", "origin", "main")
	if got := mobile.ReadFile("200_Estudos/go.md"); got != "# Go\neditado no trabalho\n" {
		t.Fatalf("celular não recebeu edição do trabalho: %q", got)
	}
	if pathExists(mobile.RootDir, "200_Estudos/slides.pdf") {
		t.Fatalf("slides.pdf não deveria ter sido espelhado para o celular")
	}

	// -------------------------------------------------------------------------
	// Etapa 4: Conflito real no mesmo .md (Celular e PC Casa editam go.md).
	// -------------------------------------------------------------------------
	mobile.WriteFile("200_Estudos/go.md", "# Go\nconflito versão celular\n")
	mobile.CommitAll("mobile conflicting edit")
	mobile.MustRunGit("push", "origin", "main")

	homeChaos.WriteFile("200_Estudos/go.md", "# Go\nconflito versão casa\n")

	// PC Casa puxa liteRemote (recebe versão do celular em homeLite) e roda chaos-sync.
	homeNode.mustRun(t, "lite", "lite-sync")
	res, err := homeNode.run(t, "chaos", "chaos-sync")
	if err == nil || res.Success || res.Category != pipeline.CategoryConflict {
		t.Fatalf("esperava conflito detectado pelo mirror.sync, obteve res=%+v err=%v", res, err)
	}

	wRec, err := homeNode.store.GetWatcher("home-chaos")
	if err != nil {
		t.Fatalf("GetWatcher: %v", err)
	}
	if wRec.Status != queue.WatcherConflictHalted {
		t.Fatalf("esperava watcher CONFLICT_HALTED após conflito, obteve %s", wRec.Status)
	}
	if got := homeChaos.ReadFile("200_Estudos/go.md"); got != "# Go\nconflito versão casa\n" {
		t.Fatalf("versão local de Casa não deveria ter sido sobrescrita: %q", got)
	}
	if got := homeLite.ReadFile("200_Estudos/go.md"); got != "# Go\nconflito versão celular\n" {
		t.Fatalf("versão do Celular em homeLite não deveria ter sido sobrescrita: %q", got)
	}
}

type mirrorTestNode struct {
	prefix string
	store  *queue.Store
	runner *pipeline.Runner
	seq    int
}

func newMirrorTestNode(t *testing.T, prefix, chaosDir, liteDir string) *mirrorTestNode {
	t.Helper()

	reg := providers.NewRegistry()
	if err := gitprovider.Register(reg); err != nil {
		t.Fatalf("git.Register: %v", err)
	}
	if err := mirrorprovider.Register(reg); err != nil {
		t.Fatalf("mirror.Register: %v", err)
	}

	dbPath := filepath.Join(t.TempDir(), prefix+"-state.db")
	store, err := queue.NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	for _, w := range []struct{ id, name, path string }{
		{prefix + "-chaos", "chaos", chaosDir},
		{prefix + "-lite", "lite", liteDir},
	} {
		if err := store.RegisterWatcher(&queue.WatcherRecord{
			ID:     w.id,
			Name:   w.name,
			Path:   w.path,
			Status: queue.WatcherHealthy,
		}); err != nil {
			t.Fatalf("RegisterWatcher %s: %v", w.id, err)
		}
	}

	gitSteps := []config.Step{
		{Action: "git.check_locks"},
		{Action: "git.add"},
		{Action: "git.commit", Params: map[string]interface{}{"message": "watchflow: auto-sync"}},
		{Action: "git.safe_sync"},
		{Action: "git.push"},
	}

	mirrorStep := config.Step{
		Action: "mirror.sync",
		Params: map[string]interface{}{
			"target":    liteDir,
			"direction": "bidirectional",
			"include":   []string{"**/*.md", "999_Sistema/scripts/**"},
			"exclude":   []string{".obsidian/**", ".venv/**"},
		},
	}

	chaosSteps := append(append([]config.Step{}, gitSteps...), mirrorStep)

	cfg := &config.Config{
		Watchers: []config.WatcherConfig{
			{Name: "chaos", Path: chaosDir, ResolvedPath: chaosDir, Pipelines: []string{"chaos-sync", "chaos-git-only"}},
			{Name: "lite", Path: liteDir, ResolvedPath: liteDir, Pipelines: []string{"lite-sync"}},
		},
		Pipelines: map[string]config.Pipeline{
			"chaos-sync":     {Timeout: "30s", MaxRetries: 1, Steps: chaosSteps},
			"chaos-git-only": {Timeout: "30s", MaxRetries: 1, Steps: gitSteps},
			"lite-sync":      {Timeout: "30s", MaxRetries: 1, Steps: gitSteps},
		},
	}

	return &mirrorTestNode{
		prefix: prefix,
		store:  store,
		runner: pipeline.NewRunner(store, reg, cfg),
	}
}

func (n *mirrorTestNode) run(t *testing.T, watcherSuffix, pipelineName string) (*pipeline.RunResult, error) {
	t.Helper()
	n.seq++
	job := &queue.Job{
		ID:           fmt.Sprintf("%s-%s-%s-%d", n.prefix, watcherSuffix, pipelineName, n.seq),
		WatcherID:    n.prefix + "-" + watcherSuffix,
		PipelineName: pipelineName,
		Status:       queue.StatusPending,
	}
	if err := n.store.EnqueueJob(job); err != nil {
		t.Fatalf("EnqueueJob: %v", err)
	}
	return n.runner.ExecuteJob(context.Background(), job)
}

func (n *mirrorTestNode) mustRun(t *testing.T, watcherSuffix, pipelineName string) {
	t.Helper()
	res, err := n.run(t, watcherSuffix, pipelineName)
	if err != nil || !res.Success {
		t.Fatalf("[%s/%s] pipeline '%s' falhou: res=%+v err=%v", n.prefix, watcherSuffix, pipelineName, res, err)
	}
}

func pathExists(root, rel string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

// newMirrorNodeWithPair monta os pipelines "chaos-pair" e "lite-pair", cada um
// com mirror.sync para a outra ponta e o mesmo state_file.
func newMirrorNodeWithPair(t *testing.T, chaosDir, liteDir, statePath string) *mirrorTestNode {
	t.Helper()
	node := newMirrorTestNode(t, "par", chaosDir, liteDir)

	reg := providers.NewRegistry()
	if err := gitprovider.Register(reg); err != nil {
		t.Fatalf("git.Register: %v", err)
	}
	if err := mirrorprovider.Register(reg); err != nil {
		t.Fatalf("mirror.Register: %v", err)
	}
	steps := func(target string) []config.Step {
		return []config.Step{
			{Action: "git.check_locks"},
			{Action: "git.add"},
			{Action: "git.commit", Params: map[string]interface{}{"message": "watchflow: auto-sync"}},
			{Action: "git.safe_sync"},
			{Action: "git.push"},
			{Action: "mirror.sync", Params: map[string]interface{}{
				"target":                target,
				"direction":             "bidirectional",
				"include":               []string{"**/*.md"},
				"delete":                true,
				"only_on_local_changes": true,
				"state_file":            statePath,
			}},
		}
	}
	node.runner = pipeline.NewRunner(node.store, reg, &config.Config{
		Watchers: []config.WatcherConfig{
			{Name: "chaos", Path: chaosDir, ResolvedPath: chaosDir, Pipelines: []string{"chaos-pair"}},
			{Name: "lite", Path: liteDir, ResolvedPath: liteDir, Pipelines: []string{"lite-pair"}},
		},
		Pipelines: map[string]config.Pipeline{
			"chaos-pair": {Timeout: "30s", MaxRetries: 1, Steps: steps(liteDir)},
			"lite-pair":  {Timeout: "30s", MaxRetries: 1, Steps: steps(chaosDir)},
		},
	})
	return node
}
