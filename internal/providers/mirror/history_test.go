package mirror

import (
	"errors"
	"testing"

	"github.com/watchflow/watchflow/internal/providers"
	"github.com/watchflow/watchflow/tests/testutil"
)

// commitVersions grava e commita em sequência as versões de nota.md.
func commitVersions(sb *testutil.GitSandbox, versions ...string) {
	for _, v := range versions {
		sb.WriteFile("nota.md", v)
		sb.CommitAll("edição")
	}
}

// TestExecuteResolvesByHistory cobre o critério de resolveByHistory: só há
// vencedor quando a versão do outro lado está no histórico dele, e só no dele.
func TestExecuteResolvesByHistory(t *testing.T) {
	cases := []struct {
		name         string
		a, b         []string // versões commitadas
		dirtyA       string   // edição não commitada em A
		wantA, wantB string
		wantConflict bool
	}{
		{name: "B à frente", a: []string{"v1\n"}, b: []string{"v1\n", "v2\n"}, wantA: "v2\n", wantB: "v2\n"},
		{name: "A à frente", a: []string{"v1\n", "v2\n"}, b: []string{"v1\n"}, wantA: "v2\n", wantB: "v2\n"},
		{name: "várias versões à frente", a: []string{"v1\n"}, b: []string{"v0\n", "v1\n", "v2\n", "v3\n"}, wantA: "v3\n", wantB: "v3\n"},
		{name: "edições independentes", a: []string{"v1\n", "a\n"}, b: []string{"v1\n", "b\n"}, wantA: "a\n", wantB: "b\n", wantConflict: true},
		{name: "volta a uma versão antiga", a: []string{"v1\n", "v2\n", "v1\n"}, b: []string{"v1\n", "v2\n"}, wantA: "v1\n", wantB: "v2\n", wantConflict: true},
		{name: "edição não commitada", a: []string{"v1\n"}, dirtyA: "rascunho\n", b: []string{"v1\n", "v2\n"}, wantA: "rascunho\n", wantB: "v2\n", wantConflict: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, b := testutil.NewGitSandbox(t), testutil.NewGitSandbox(t)
			commitVersions(a, tc.a...)
			commitVersions(b, tc.b...)
			if tc.dirtyA != "" {
				a.WriteFile("nota.md", tc.dirtyA)
			}

			res, err := (&SyncAction{}).Execute(&providers.StepContext{
				BasePath:   a.RootDir,
				StepParams: map[string]interface{}{"target": b.RootDir, "include": []string{"**/*.md"}},
			})
			if tc.wantConflict {
				if !errors.Is(err, providers.ErrConflict) {
					t.Fatalf("esperava conflito, obteve res=%+v err=%v", res, err)
				}
			} else if err != nil {
				t.Fatalf("não esperava erro: %v", err)
			}
			if gotA, gotB := a.ReadFile("nota.md"), b.ReadFile("nota.md"); gotA != tc.wantA || gotB != tc.wantB {
				t.Errorf("A=%q B=%q, esperava A=%q B=%q", gotA, gotB, tc.wantA, tc.wantB)
			}
		})
	}
}

// TestExecuteHistoryIsAllOrNothing: um conflito real mantém todos parados.
func TestExecuteHistoryIsAllOrNothing(t *testing.T) {
	a, b := testutil.NewGitSandbox(t), testutil.NewGitSandbox(t)
	commitVersions(a, "v1\n")
	commitVersions(b, "v1\n", "v2\n")
	a.WriteFile("outra.md", "a\n")
	a.CommitAll("outra")
	b.WriteFile("outra.md", "b\n")
	b.CommitAll("outra")

	_, err := (&SyncAction{}).Execute(&providers.StepContext{
		BasePath:   a.RootDir,
		StepParams: map[string]interface{}{"target": b.RootDir, "include": []string{"**/*.md"}},
	})
	if !errors.Is(err, providers.ErrConflict) {
		t.Fatalf("esperava conflito, obteve %v", err)
	}
	if got := a.ReadFile("nota.md"); got != "v1\n" {
		t.Errorf("nenhum arquivo deveria ter sido tocado, obteve %q", got)
	}
}
