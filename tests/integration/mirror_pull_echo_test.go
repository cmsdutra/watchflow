package integration_test

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/watchflow/watchflow/internal/normalizer"
	"github.com/watchflow/watchflow/internal/pipeline"
	"github.com/watchflow/watchflow/internal/providers"
	gitprovider "github.com/watchflow/watchflow/internal/providers/git"
	mirrorprovider "github.com/watchflow/watchflow/internal/providers/mirror"
	"github.com/watchflow/watchflow/internal/queue"
	"github.com/watchflow/watchflow/internal/watcher"
	"github.com/watchflow/watchflow/tests/testutil"
)

// TestSafeSync_PullDeArquivamentoNaoGeraEventos reproduz o gatilho do conflito
// falso de 2026-12-11: um pull que move uma pasta inteira. O diff com detecção
// de renames só listava o caminho novo, e a remoção do antigo e os eventos das
// pastas passavam pelo filtro como se fossem edição do usuário.
func TestSafeSync_PullDeArquivamentoNaoGeraEventos(t *testing.T) {
	remote := testutil.NewBareRepo(t)
	origem := testutil.NewGitSandbox(t)
	origem.WriteFile("fica.md", "fica\n")
	origem.WriteFile("Trabalho/tarefa 1/task.md", "# Tarefa\nconteúdo da tarefa\n")
	origem.WriteFile("Trabalho/tarefa 1/apoio/Memória.md", "# Memória\nnome com acento\n")
	origem.WriteFile("Trabalho/tarefa 2/task.md", "# Outra\n")
	origem.CommitAll("inicial")
	origem.MustRunGit("remote", "add", "origin", remote)
	origem.MustRunGit("push", "-u", "origin", "main")

	destino := testutil.CloneRepo(t, remote)

	if err := os.MkdirAll(filepath.Join(origem.RootDir, "Arquivo", "2026"), 0o755); err != nil {
		t.Fatal(err)
	}
	origem.MustRunGit("mv", "Trabalho/tarefa 1", "Arquivo/2026/tarefa 1")
	origem.WriteFile("Área/Ação.md", "nota nova com acento\n")
	origem.CommitAll("arquiva a tarefa 1")
	origem.MustRunGit("push", "origin", "main")

	normalizer.DefaultEchoSuppressor.Clear()
	t.Cleanup(normalizer.DefaultEchoSuppressor.Clear)

	filter, err := normalizer.NewFilter(destino.RootDir, []string{".git", ".git/**"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := watcher.New("destino", destino.RootDir)
	if err != nil {
		t.Fatal(err)
	}
	w.Start(ctx)
	defer func() { _ = w.Close() }()

	res, err := (&gitprovider.SafeSyncAction{}).Execute(&providers.StepContext{
		Context: ctx, BasePath: destino.RootDir, WatcherName: "destino",
	})
	if err != nil || !res.Success {
		t.Fatalf("safe_sync falhou: res=%+v err=%v", res, err)
	}

	// Coleta o que o kernel entregar logo após o pull.
	var passaram []string
	deadline := time.After(time.Second)
coleta:
	for {
		select {
		case ev := <-w.Events():
			if n, ok := filter.Normalize(ev); ok {
				passaram = append(passaram, n.RelPath+" ("+string(n.Op)+")")
			}
		case <-deadline:
			break coleta
		}
	}
	if len(passaram) > 0 {
		sort.Strings(passaram)
		t.Fatalf("o pull gerou %d evento(s) tratado(s) como edição local:\n%s",
			len(passaram), strings.Join(passaram, "\n"))
	}

	// Pasta que já existia e continua existindo não pode ficar cega depois do pull.
	if normalizer.DefaultEchoSuppressor.IsSuppressed(filepath.Join(destino.RootDir, "Trabalho")) {
		t.Errorf("a pasta 'Trabalho' já existia e deveria ter saído da supressão ao fim do pull")
	}
}

// TestMirror_PullsDefasadosNaoGeramConflito reproduz a outra metade do caso: os
// dois repositórios do par são atualizados por pull, em momentos diferentes, e
// só depois há uma edição local. Sem registrar no manifesto o que os pulls já
// deixaram igual, a base ficava velha e a edição de um lado só virava conflito.
func TestMirror_PullsDefasadosNaoGeramConflito(t *testing.T) {
	chaosRemote, liteRemote := testutil.NewBareRepo(t), testutil.NewBareRepo(t)

	semeia := func(remote string) *testutil.GitSandbox {
		sb := testutil.NewGitSandbox(t)
		sb.WriteFile("conto.md", "v1\n")
		sb.WriteFile("Trabalho/task.md", "v1\n")
		sb.CommitAll("inicial")
		sb.MustRunGit("remote", "add", "origin", remote)
		sb.MustRunGit("push", "-u", "origin", "main")
		return sb
	}
	outroChaos, outroLite := semeia(chaosRemote), semeia(liteRemote)
	chaos, lite := testutil.CloneRepo(t, chaosRemote), testutil.CloneRepo(t, liteRemote)

	node := newMirrorPairNode(t, chaos.RootDir, lite.RootDir)
	node.mustRunChanged(t, "chaos", "conto.md") // monta o manifesto com a v1

	publica := func(sb *testutil.GitSandbox, conto, task string) {
		sb.WriteFile("conto.md", conto)
		sb.WriteFile("Trabalho/task.md", task)
		sb.CommitAll("edição na outra máquina")
		sb.MustRunGit("push", "origin", "main")
	}

	// A outra máquina edita e publica os dois repositórios; aqui só há pull.
	publica(outroChaos, "v2\n", "v2\n")
	node.mustRunChanged(t, "chaos")
	publica(outroLite, "v2\n", "v2\n")
	node.mustRunChanged(t, "lite")

	manifest, err := mirrorprovider.LoadManifest(node.statePath)
	if err != nil {
		t.Fatal(err)
	}
	v1, err := mirrorprovider.LoadManifest(node.statePathV1)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Files["conto.md"] == v1.Files["conto.md"] {
		t.Fatalf("o manifesto continuou na v1 depois de os dois lados chegarem à v2 por pull")
	}

	// Chega ao chaos o commit que remove a tarefa; o lite ainda não recebeu o
	// seu. Uma edição local dispara o espelho nesse intervalo.
	outroChaos.RemoveFile("Trabalho/task.md")
	outroChaos.CommitAll("arquiva a tarefa")
	outroChaos.MustRunGit("push", "origin", "main")
	node.mustRunChanged(t, "chaos")

	chaos.WriteFile("conto.md", "v3 local\n")
	node.mustRunChanged(t, "chaos", "conto.md")

	if pathExists(lite.RootDir, "Trabalho/task.md") {
		t.Errorf("a remoção da tarefa deveria ter chegado ao lite")
	}
	if got := lite.ReadFile("conto.md"); got != "v3 local\n" {
		t.Errorf("a edição local deveria ter chegado ao lite, obteve %q", got)
	}
}

// TestMirror_PullNaoEscondeConflitoReal garante que a atualização do manifesto
// no pull só registra o que está igual dos dois lados.
func TestMirror_PullNaoEscondeConflitoReal(t *testing.T) {
	chaosRemote, liteRemote := testutil.NewBareRepo(t), testutil.NewBareRepo(t)
	chaos, outroLite := testutil.NewGitSandbox(t), testutil.NewGitSandbox(t)
	for sb, remote := range map[*testutil.GitSandbox]string{chaos: chaosRemote, outroLite: liteRemote} {
		sb.WriteFile("nota.md", "v1\n")
		sb.CommitAll("inicial")
		sb.MustRunGit("remote", "add", "origin", remote)
		sb.MustRunGit("push", "-u", "origin", "main")
	}
	lite := testutil.CloneRepo(t, liteRemote)
	node := newMirrorPairNode(t, chaos.RootDir, lite.RootDir)
	node.mustRunChanged(t, "chaos", "nota.md")

	outroLite.WriteFile("nota.md", "versão do celular\n")
	outroLite.CommitAll("celular")
	outroLite.MustRunGit("push", "origin", "main")
	chaos.WriteFile("nota.md", "versão do computador\n")
	node.mustRunChanged(t, "lite") // só pull: não copia nem acusa nada

	res, err := node.runChanged(t, "chaos", "nota.md")
	if err == nil || res.Category != pipeline.CategoryConflict {
		t.Fatalf("esperava conflito real, obteve res=%+v err=%v", res, err)
	}
	if chaos.ReadFile("nota.md") != "versão do computador\n" || lite.ReadFile("nota.md") != "versão do celular\n" {
		t.Errorf("nenhum dos lados deveria ter sido sobrescrito")
	}
}

// mirrorPairNode é uma máquina com o par configurado como o README recomenda:
// mirror.sync nas duas pontas, only_on_local_changes e um manifesto só.
type mirrorPairNode struct {
	*mirrorTestNode
	statePath   string
	statePathV1 string // cópia do manifesto da primeira execução
}

func newMirrorPairNode(t *testing.T, chaosDir, liteDir string) *mirrorPairNode {
	t.Helper()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "par.json")
	return &mirrorPairNode{
		mirrorTestNode: newMirrorNodeWithPair(t, chaosDir, liteDir, statePath),
		statePath:      statePath,
		statePathV1:    filepath.Join(dir, "par-v1.json"),
	}
}

// runChanged executa o pipeline da ponta com os arquivos alterados localmente;
// sem nenhum, equivale ao disparo pelo pull_interval.
func (n *mirrorPairNode) runChanged(t *testing.T, side string, changed ...string) (*pipeline.RunResult, error) {
	t.Helper()
	job := n.enqueue(t, side, side+"-pair", changed)
	res, err := n.runner.ExecuteJob(context.Background(), job)
	if _, statErr := os.Stat(n.statePathV1); os.IsNotExist(statErr) {
		if data, readErr := os.ReadFile(n.statePath); readErr == nil {
			if writeErr := os.WriteFile(n.statePathV1, data, 0o600); writeErr != nil {
				t.Fatal(writeErr)
			}
		}
	}
	return res, err
}

func (n *mirrorPairNode) mustRunChanged(t *testing.T, side string, changed ...string) {
	t.Helper()
	if res, err := n.runChanged(t, side, changed...); err != nil || !res.Success {
		t.Fatalf("[%s] pipeline falhou: res=%+v err=%v", side, res, err)
	}
}

func (n *mirrorTestNode) enqueue(t *testing.T, side, pipelineName string, changed []string) *queue.Job {
	t.Helper()
	n.seq++
	job := &queue.Job{
		ID:           n.prefix + "-" + side + "-" + time.Now().Format("150405.000000000"),
		WatcherID:    n.prefix + "-" + side,
		PipelineName: pipelineName,
		Status:       queue.StatusPending,
		PayloadFiles: changed,
	}
	if err := n.store.EnqueueJob(job); err != nil {
		t.Fatalf("EnqueueJob: %v", err)
	}
	return job
}

// TestMirror_EdicaoRecebidaComDaemonParado: com o daemon parado, outra máquina
// publica uma nota nos dois repositórios do par e, depois, o celular a edita só
// no lite. Ao religar, cada lado recebe por pull uma versão diferente, e as duas
// pastas nunca estiveram iguais aqui. Só o lite avançou: não há conflito.
func TestMirror_EdicaoRecebidaComDaemonParado(t *testing.T) {
	for _, tc := range []struct {
		name     string
		notaNova bool
	}{{"nota nova", true}, {"nota existente", false}} {
		t.Run(tc.name, func(t *testing.T) {
			chaosRemote, liteRemote := testutil.NewBareRepo(t), testutil.NewBareRepo(t)
			semeia := func(remote string) *testutil.GitSandbox {
				sb := testutil.NewGitSandbox(t)
				sb.WriteFile("base.md", "v1\n")
				if !tc.notaNova {
					sb.WriteFile("nota.md", "v0\n")
				}
				sb.CommitAll("inicial")
				sb.MustRunGit("remote", "add", "origin", remote)
				sb.MustRunGit("push", "-u", "origin", "main")
				return sb
			}
			outroChaos, outroLite := semeia(chaosRemote), semeia(liteRemote)
			chaos, lite := testutil.CloneRepo(t, chaosRemote), testutil.CloneRepo(t, liteRemote)
			node := newMirrorPairNode(t, chaos.RootDir, lite.RootDir)
			node.mustRunChanged(t, "chaos", "base.md")

			publica := func(sb *testutil.GitSandbox, conteudo string) {
				sb.WriteFile("nota.md", conteudo)
				sb.CommitAll("edição")
				sb.MustRunGit("push", "origin", "main")
			}
			publica(outroChaos, "v1\n")
			publica(outroLite, "v1\n")
			publica(outroLite, "v2 do celular\n")

			node.mustRunChanged(t, "chaos")
			node.mustRunChanged(t, "lite")
			chaos.WriteFile("base.md", "edição local\n")
			node.mustRunChanged(t, "chaos", "base.md")

			if c, l := chaos.ReadFile("nota.md"), lite.ReadFile("nota.md"); c != "v2 do celular\n" || l != c {
				t.Errorf("a edição do celular deveria estar nos dois lados: chaos=%q lite=%q", c, l)
			}
		})
	}
}
