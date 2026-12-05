package git

import (
	"context"
	"strings"
	"testing"

	"github.com/watchflow/watchflow/internal/pipeline"
	"github.com/watchflow/watchflow/tests/testutil"
)

// stageBlob põe um caminho no índice sem criar o arquivo no disco. É o que
// permite testar nomes que o NTFS nem deixa criar também no Windows: o
// protectNTFS só é desligado aqui, no preparo, nunca no código testado.
func stageBlob(t *testing.T, sb *testutil.GitSandbox, path, content string) {
	t.Helper()
	sb.WriteFile("blob.tmp", content)
	sha := strings.TrimSpace(sb.MustRunGit("hash-object", "-w", "blob.tmp"))
	sb.RemoveFile("blob.tmp")
	sb.MustRunGit("-c", "core.protectNTFS=false", "update-index", "--add", "--cacheinfo", "100644,"+sha+","+path)
}

func stagedPaths(t *testing.T, sb *testutil.GitSandbox) string {
	t.Helper()
	return sb.MustRunGit("diff", "--cached", "--name-status", "--no-renames")
}

// Issue #7: os inválidos saem do stage, os válidos do mesmo lote ficam.
func TestHoldNonPortablePaths_KeepsValidFilesStaged(t *testing.T) {
	sb := testutil.NewGitSandbox(t)
	sb.WriteFile("todos1.md", "rastreado")
	sb.CommitAll("inicial")

	stageBlob(t, sb, "valida.md", "ok")
	stageBlob(t, sb, "Valor da Execução / Cálculo / Atualização.md", "")
	stageBlob(t, sb, "Reunião: pauta.md", "x")
	stageBlob(t, sb, "notas/con.md", "x")
	// Como pathspec, "todos*.md" casaria com todos1.md. Se o rm --cached não
	// fosse literal, a remoção de todos1.md iria para o commit.
	stageBlob(t, sb, "todos*.md", "x")

	held, err := holdNonPortablePaths(context.Background(), sb.RootDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 4 {
		t.Fatalf("esperava 4 caminhos retidos, obteve %d: %+v", len(held), held)
	}

	staged := stagedPaths(t, sb)
	if !strings.Contains(staged, "A\tvalida.md") {
		t.Errorf("o arquivo válido deveria continuar no stage:\n%s", staged)
	}
	if strings.Count(strings.TrimSpace(staged), "\n") != 0 {
		t.Errorf("só valida.md deveria restar no stage:\n%s", staged)
	}
	if strings.Contains(staged, "todos1.md") {
		t.Errorf("curinga no pathspec marcou um arquivo válido para remoção:\n%s", staged)
	}
}

// Num rename para nome inválido, segurar só o destino publicaria a remoção do
// nome antigo e a nota sumiria das outras máquinas.
func TestHoldNonPortablePaths_RenameKeepsOldName(t *testing.T) {
	sb := testutil.NewGitSandbox(t)
	sb.WriteFile("nota.md", "conteúdo da nota que não pode sumir")
	sb.CommitAll("inicial")

	sb.MustRunGit("rm", "--cached", "-q", "nota.md")
	stageBlob(t, sb, "nota: v2.md", "conteúdo da nota que não pode sumir")

	held, err := holdNonPortablePaths(context.Background(), sb.RootDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 1 || held[0].path != "nota: v2.md" {
		t.Fatalf("esperava reter o destino do rename, obteve %+v", held)
	}
	if staged := stagedPaths(t, sb); strings.TrimSpace(staged) != "" {
		t.Errorf("o stage deveria voltar ao HEAD (sem remoção de nota.md):\n%s", staged)
	}
}

func TestHoldNonPortablePaths_NothingToHold(t *testing.T) {
	sb := testutil.NewGitSandbox(t)
	stageBlob(t, sb, "a.md", "x")

	held, err := holdNonPortablePaths(context.Background(), sb.RootDir)
	if err != nil || len(held) != 0 {
		t.Fatalf("nada deveria ser retido: %+v, %v", held, err)
	}
}

func TestDescribeHeldPaths_LimitsList(t *testing.T) {
	var held []heldPath
	for _, p := range []string{"a:", "b:", "c:", "d:", "e:", "f:", "g:"} {
		held = append(held, heldPath{p, "x"})
	}
	msg := describeHeldPaths(held)
	for _, part := range []string{"7 arquivo(s) fora do commit", "'e:'", "e mais 2", "Renomeie"} {
		if !strings.Contains(msg, part) {
			t.Errorf("faltou %q em %q", part, msg)
		}
	}
	if strings.Contains(msg, "'f:'") {
		t.Errorf("deveria citar no máximo %d caminhos: %s", maxHeldListed, msg)
	}
}

// Lado Windows: o merge recusado vira falha fatal com instrução, e não
// conflito (que pararia o watcher em CONFLICT_HALTED) nem erro transitório.
func TestInvalidPathFailure(t *testing.T) {
	gitErr := errorString("git merge --ff-only origin/master: error: invalid path 'Valor da Execução / Cálculo / Atualização.md'")

	res, err := invalidPathFailure(gitErr)
	if res == nil || err == nil {
		t.Fatal("esperava reconhecer o erro de caminho inválido")
	}
	for _, part := range []string{"'Valor da Execução / Cálculo / Atualização.md'", "termina em espaço", "Renomeie ou remova"} {
		if !strings.Contains(res.ErrorMessage, part) {
			t.Errorf("faltou %q em %q", part, res.ErrorMessage)
		}
	}
	if cat := pipeline.ClassifyError(err, res); cat != pipeline.CategoryFatal {
		t.Errorf("categoria = %v, esperava fatal", cat)
	}

	if res, err := invalidPathFailure(errorString("fatal: not a git repository")); res != nil || err != nil {
		t.Error("outro erro não deveria ser reinterpretado")
	}
}

type errorString string

func (e errorString) Error() string { return string(e) }
