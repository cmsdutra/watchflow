package config

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestGitIndexTracks(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git não instalado")
	}
	for _, version := range []string{"2", "3", "4"} {
		t.Run("v"+version, func(t *testing.T) {
			repo := t.TempDir()
			gitRun(t, repo, "init", "-q")
			// Nomes de tamanhos variados exercitam o preenchimento das entradas
			// v2/v3 e a compressão de prefixo da v4.
			names := []string{"a.md", "dir/b.md", "dir/sub/.watchflow-mirror.json", "dir/subpasta/c.md", "z"}
			for _, n := range names {
				full := filepath.Join(repo, filepath.FromSlash(n))
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte(n), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			gitRun(t, repo, "add", ".")
			gitRun(t, repo, "update-index", "--index-version", version)
			if version == "3" {
				// Entrada com flag estendida (intent-to-add) força o formato v3.
				if err := os.WriteFile(filepath.Join(repo, "novo.md"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
				gitRun(t, repo, "add", "-N", "novo.md")
				names = append(names, "novo.md")
			}
			for _, n := range names {
				if !gitIndexTracks(repo, n) {
					t.Errorf("%s deveria estar rastreado", n)
				}
			}
			for _, n := range []string{"dir", ".watchflow-mirror.json", "dir/sub", "nada.md"} {
				if gitIndexTracks(repo, n) {
					t.Errorf("%s não deveria estar rastreado", n)
				}
			}
		})
	}
}

func TestLintMirrorStateTracked(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git não instalado")
	}
	chaos := t.TempDir()
	lite := t.TempDir()
	gitRun(t, lite, "init", "-q")
	state := filepath.Join(lite, ".watchflow-mirror.json")
	if err := os.WriteFile(state, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf(`
version: 1
watchers:
  - name: chaos
    path: %[1]q
    pipelines: [a]
  - name: lite
    path: %[2]q
    pipelines: [b]
pipelines:
  a:
    steps:
      - action: mirror.sync
        params: { target: %[2]q, state_file: %[3]q }
  b:
    steps:
      - action: mirror.sync
        params: { target: %[1]q, state_file: %[3]q }
`, chaos, lite, state)

	if got := lintMessages(Lint(lintFixture(t, body)), LintMirrorStateTracked); len(got) != 0 {
		t.Fatalf("manifesto não rastreado não deveria gerar aviso: %v", got)
	}

	gitRun(t, lite, "add", ".watchflow-mirror.json")
	got := lintMessages(Lint(lintFixture(t, body)), LintMirrorStateTracked)
	if len(got) != 1 {
		t.Fatalf("esperava 1 aviso (o manifesto é o mesmo nas duas pontas), veio %v", got)
	}
	if !strings.Contains(got[0], "git rm --cached .watchflow-mirror.json") {
		t.Errorf("aviso sem a migração:\n%s", got[0])
	}
}
