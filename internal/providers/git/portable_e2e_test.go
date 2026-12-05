package git_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/watchflow/watchflow/internal/providers"
	gitprovider "github.com/watchflow/watchflow/internal/providers/git"
	"github.com/watchflow/watchflow/tests/testutil"
)

// Estes testes criam no disco nomes que o NTFS recusa, por isso só rodam fora
// do Windows (o CI cobre no Ubuntu). No Windows a lógica de quarentena é
// coberta em hold_test.go, que monta os caminhos direto no índice.
func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("o NTFS não permite criar os nomes que este teste exercita")
	}
}

func addAndCommit(t *testing.T, sb *testutil.GitSandbox, params map[string]interface{}) *providers.StepResult {
	t.Helper()
	ctx := &providers.StepContext{
		Context:     context.Background(),
		BasePath:    sb.RootDir,
		WatcherName: "vault",
		StepParams:  params,
	}
	addRes, err := (&gitprovider.AddAction{}).Execute(ctx)
	if err != nil || !addRes.Success {
		t.Fatalf("git.add falhou: %+v, %v", addRes, err)
	}
	if _, err := (&gitprovider.CommitAction{}).Execute(ctx); err != nil {
		t.Fatalf("git.commit falhou: %v", err)
	}
	return addRes
}

// Issue #7, critérios 1 e 2: no Linux o caminho inválido não é commitado, o
// motivo é reportado, e o resto do lote é sincronizado normalmente.
func TestAdd_HoldsWindowsInvalidPathsOutOfCommit(t *testing.T) {
	skipOnWindows(t)
	sb := testutil.NewGitSandbox(t)
	sb.WriteFile("inicial.md", "x")
	sb.CommitAll("inicial")

	sb.WriteFile("Valor da Execução / Cálculo / Atualização.md", "")
	sb.WriteFile("Reunião: pauta.md", "x")
	sb.WriteFile("boa.md", "sincroniza")

	res := addAndCommit(t, sb, nil)

	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "2 arquivo(s) fora do commit") {
		t.Fatalf("esperava aviso citando 2 arquivos, obteve %q", res.Warnings)
	}

	tree := headTree(sb)
	if !strings.Contains(tree, "boa.md") {
		t.Errorf("o arquivo válido do mesmo lote deveria ter sido commitado:\n%s", tree)
	}
	if strings.Contains(tree, "Reunião") || strings.Contains(tree, "Cálculo") {
		t.Errorf("caminho inválido entrou no commit:\n%s", tree)
	}

	// O arquivo do usuário fica intacto no disco.
	if _, err := os.Stat(filepath.Join(sb.RootDir, "Reunião: pauta.md")); err != nil {
		t.Errorf("o arquivo retido deveria continuar no disco: %v", err)
	}
}

// Quem só sincroniza entre Linux e macOS pode desligar a verificação.
func TestAdd_PortablePathsDisabled(t *testing.T) {
	skipOnWindows(t)
	sb := testutil.NewGitSandbox(t)
	sb.WriteFile("inicial.md", "x")
	sb.CommitAll("inicial")
	sb.WriteFile("Reunião: pauta.md", "x")

	res := addAndCommit(t, sb, map[string]interface{}{"portable_paths": false})

	if len(res.Warnings) != 0 {
		t.Errorf("com portable_paths: false não deveria haver aviso: %q", res.Warnings)
	}
	if tree := headTree(sb); !strings.Contains(tree, "Reunião") {
		t.Errorf("com a verificação desligada o arquivo deveria ser commitado:\n%s", tree)
	}
}

func TestAdd_ValidatesPortablePathsParam(t *testing.T) {
	a := &gitprovider.AddAction{}
	if err := a.Validate(map[string]interface{}{"portable_paths": "sim"}); err == nil {
		t.Error("portable_paths não booleano deveria ser recusado")
	}
	if err := a.Validate(map[string]interface{}{"portable_paths": false}); err != nil {
		t.Errorf("portable_paths booleano deveria ser aceito: %v", err)
	}
}

// headTree lista os caminhos do HEAD sem o escape de core.quotePath: com ele,
// "Reunião" sai como "Reuni\303\243o" e uma checagem de ausência por substring
// passaria sem checar nada.
func headTree(sb *testutil.GitSandbox) string {
	return strings.ReplaceAll(sb.MustRunGit("ls-tree", "-r", "-z", "--name-only", "HEAD"), "\x00", "\n")
}
