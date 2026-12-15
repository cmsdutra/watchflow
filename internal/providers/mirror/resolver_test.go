package mirror

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/watchflow/watchflow/internal/providers"
	"github.com/watchflow/watchflow/tests/testutil"
)

// O resolvedor dos testes é o próprio binário de teste, reexecutado com
// WF_TEST_RESOLVER (padrão "helper process"): funciona igual no Linux e no
// Windows, sem depender de shell.
func TestHelperResolver(t *testing.T) {
	mode := os.Getenv("WF_TEST_RESOLVER")
	if mode == "" {
		return
	}
	args := os.Args
	reqPath, respPath := args[len(args)-2], args[len(args)-1]
	if os.Getenv("WATCHFLOW_CONFLICT_REQUEST") != reqPath || os.Getenv("WATCHFLOW_CONFLICT_RESPONSE") != respPath {
		_, _ = os.Stderr.WriteString("variáveis de ambiente não batem com os argumentos")
		os.Exit(3)
	}
	raw, err := os.ReadFile(reqPath)
	if err != nil {
		os.Exit(4)
	}
	var req ResolverRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		os.Exit(5)
	}

	resp := ResolverResponse{Protocol: ResolverProtocol}
	for _, c := range req.Conflicts {
		d := ResolverDecision{ID: c.ID, Path: c.Path, Rule: "teste"}
		switch mode {
		case "take_a", "take_b", "delete", "halt":
			d.Action = mode
		case "write":
			// Grava a junção das versões, com a base (se veio) na frente.
			var parts []string
			for _, v := range []*ResolverVersion{c.Base, c.A, c.B} {
				if v != nil && v.File != "" {
					b, _ := os.ReadFile(filepath.Join(req.Workdir, filepath.FromSlash(v.File)))
					parts = append(parts, strings.TrimSpace(string(b)))
				}
			}
			_ = os.WriteFile(filepath.Join(req.Workdir, c.ID+"-final"), []byte(strings.Join(parts, "|")+"\n"), 0o600)
			d.Action, d.File = ActionWrite, c.ID+"-final"
		case "keep_both":
			d.Action = ActionTakeA
			d.ExtraFiles = []ResolverExtraFile{{Path: strings.TrimSuffix(c.Path, ".md") + " (conflito).md", File: c.B.File}}
		case "extra_excluded":
			d.Action = ActionTakeA
			d.ExtraFiles = []ResolverExtraFile{{Path: "fora.txt", File: c.B.File}}
		case "escape":
			d.Action, d.File = ActionWrite, "../fora"
		case "unknown_id":
			d.ID, d.Action = "zzz", ActionTakeA
		case "garbage":
			_ = os.WriteFile(respPath, []byte("{não é json"), 0o600)
			os.Exit(0)
		case "fail":
			_, _ = os.Stderr.WriteString("regras inválidas")
			os.Exit(1)
		case "sleep":
			time.Sleep(10 * time.Second)
		}
		resp.Decisions = append(resp.Decisions, d)
	}
	out, _ := json.Marshal(resp)
	_ = os.WriteFile(respPath, out, 0o600)
	os.Exit(0)
}

// conflictFixture monta um par com nota.md espelhada e depois editada nos dois
// lados, com o manifesto fora das pastas.
type conflictFixture struct {
	a, b, state string
}

func newConflictFixture(t *testing.T, aDir, bDir, base, editA, editB string) conflictFixture {
	t.Helper()
	f := conflictFixture{a: aDir, b: bDir, state: filepath.Join(t.TempDir(), "manifesto.json")}
	writeTestFile(t, f.a, "nota.md", base)
	if _, err := (&SyncAction{}).Execute(&providers.StepContext{BasePath: f.a, StepParams: f.params("")}); err != nil {
		t.Fatalf("sync inicial: %v", err)
	}
	if editA == "" {
		_ = os.Remove(filepath.Join(f.a, "nota.md"))
	} else {
		writeTestFile(t, f.a, "nota.md", editA)
	}
	if editB == "" {
		_ = os.Remove(filepath.Join(f.b, "nota.md"))
	} else {
		writeTestFile(t, f.b, "nota.md", editB)
	}
	return f
}

func (f conflictFixture) params(mode string, extra ...interface{}) map[string]interface{} {
	p := map[string]interface{}{
		"target":     f.b,
		"include":    []string{"**/*.md"},
		"state_file": f.state,
	}
	if mode != "" {
		p["conflict_resolver"] = []string{os.Args[0], "-test.run=^TestHelperResolver$", "--"}
	}
	for i := 0; i+1 < len(extra); i += 2 {
		p[extra[i].(string)] = extra[i+1]
	}
	return p
}

func (f conflictFixture) run(t *testing.T, mode string, extra ...interface{}) (*providers.StepResult, error) {
	t.Helper()
	t.Setenv("WF_TEST_RESOLVER", mode)
	return (&SyncAction{}).Execute(&providers.StepContext{BasePath: f.a, StepParams: f.params(mode, extra...)})
}

func TestResolverDecisionsApplyToBothSides(t *testing.T) {
	cases := []struct {
		mode         string
		editA, editB string
		want         string // "" = removido dos dois lados
	}{
		{mode: "take_a", editA: "a\n", editB: "b\n", want: "a\n"},
		{mode: "take_b", editA: "a\n", editB: "b\n", want: "b\n"},
		{mode: "write", editA: "a\n", editB: "b\n", want: "a|b\n"}, // sem Git: base sem conteúdo
		{mode: "delete", editA: "a\n", editB: "b\n", want: ""},
		{mode: "take_a", editA: "", editB: "b\n", want: ""},    // removido em A: take_a remove
		{mode: "take_b", editA: "", editB: "b\n", want: "b\n"}, // removido em A: take_b restaura
	}
	for _, tc := range cases {
		t.Run(tc.mode+"/"+strings.TrimSpace(tc.editA+tc.editB), func(t *testing.T) {
			f := newConflictFixture(t, t.TempDir(), t.TempDir(), "base\n", tc.editA, tc.editB)
			res, err := f.run(t, tc.mode)
			if err != nil {
				t.Fatalf("esperava resolução, obteve res=%+v err=%v", res, err)
			}
			for _, root := range []string{f.a, f.b} {
				if tc.want == "" {
					if fileExists(root, "nota.md") {
						t.Errorf("nota.md deveria ter saído de %s", root)
					}
					continue
				}
				if got := readTestFile(t, root, "nota.md"); got != tc.want {
					t.Errorf("%s: %q, esperava %q", root, got, tc.want)
				}
			}
			// A rodada seguinte não pode ver conflito: o manifesto ficou em dia.
			res, err = f.run(t, "")
			if err != nil || !res.Skipped {
				t.Errorf("rodada seguinte: res=%+v err=%v", res, err)
			}
		})
	}
}

func TestResolverHaltsWithoutTouchingDisk(t *testing.T) {
	for _, mode := range []string{"halt", "garbage", "fail", "escape", "unknown_id", "extra_excluded", "sleep"} {
		t.Run(mode, func(t *testing.T) {
			f := newConflictFixture(t, t.TempDir(), t.TempDir(), "base\n", "a\n", "b\n")
			res, err := f.run(t, mode, "conflict_resolver_timeout", "500ms")
			if !errors.Is(err, providers.ErrConflict) || res == nil || !res.ConflictErr {
				t.Fatalf("esperava conflito, obteve res=%+v err=%v", res, err)
			}
			if !strings.Contains(res.ErrorMessage, "resolvedor") {
				t.Errorf("a mensagem deveria citar o resolvedor: %s", res.ErrorMessage)
			}
			if readTestFile(t, f.a, "nota.md") != "a\n" || readTestFile(t, f.b, "nota.md") != "b\n" {
				t.Errorf("o disco não podia mudar")
			}
			if fileExists(f.a, "fora.txt") || fileExists(f.b, "fora.txt") {
				t.Errorf("arquivo extra fora do espelho não podia ser gravado")
			}
		})
	}
}

func TestResolverKeepBothWritesExtraFile(t *testing.T) {
	f := newConflictFixture(t, t.TempDir(), t.TempDir(), "base\n", "a\n", "b\n")
	if _, err := f.run(t, "keep_both"); err != nil {
		t.Fatalf("esperava resolução: %v", err)
	}
	for _, root := range []string{f.a, f.b} {
		if readTestFile(t, root, "nota.md") != "a\n" || readTestFile(t, root, "nota (conflito).md") != "b\n" {
			t.Errorf("%s: esperava nota.md=a e a cópia de conflito=b", root)
		}
	}
	if res, err := f.run(t, ""); err != nil || !res.Skipped {
		t.Errorf("rodada seguinte: res=%+v err=%v", res, err)
	}
}

// A base vem do histórico do Git quando o manifesto tem o hash dela, e a pasta
// do pedido fica guardada com as três versões.
func TestResolverRequestCarriesBaseFromHistory(t *testing.T) {
	sbA := testutil.NewGitSandbox(t)
	sbA.WriteFile("nota.md", "base\n")
	sbA.CommitAll("base")
	f := conflictFixture{a: sbA.RootDir, b: t.TempDir(), state: filepath.Join(t.TempDir(), "manifesto.json")}
	if _, err := (&SyncAction{}).Execute(&providers.StepContext{BasePath: f.a, StepParams: f.params("")}); err != nil {
		t.Fatalf("sync inicial: %v", err)
	}
	writeTestFile(t, f.a, "nota.md", "a\n")
	writeTestFile(t, f.b, "nota.md", "b\n")

	res, err := f.run(t, "write")
	if err != nil {
		t.Fatalf("esperava resolução: %v", err)
	}
	if got := readTestFile(t, f.a, "nota.md"); got != "base|a|b\n" {
		t.Errorf("o resolvedor devia receber a base: %q", got)
	}
	if !strings.Contains(res.Output, "resolvedor") {
		t.Errorf("a saída devia citar o resolvedor: %s", res.Output)
	}

	root := filepath.Join(filepath.Dir(f.state), "conflict-resolver")
	dirs, _ := os.ReadDir(root)
	if len(dirs) != 1 {
		t.Fatalf("esperava uma pasta de pedido em %s, achei %d", root, len(dirs))
	}
	work := filepath.Join(root, dirs[0].Name())
	for _, name := range []string{"request.json", "response.json", "c001/a", "c001/b", "c001/base"} {
		if !fileExists(work, name) {
			t.Errorf("a pasta do pedido devia guardar %s", name)
		}
	}
	var req ResolverRequest
	raw, _ := os.ReadFile(filepath.Join(work, "request.json"))
	if err := json.Unmarshal(raw, &req); err != nil || req.Protocol != ResolverProtocol ||
		len(req.Conflicts) != 1 || req.Conflicts[0].Kind != ConflictModifiedBoth {
		t.Errorf("pedido inesperado: %s (%v)", raw, err)
	}
}

func TestResolverParams(t *testing.T) {
	action := &SyncAction{}
	ok := map[string]interface{}{"target": "/tmp/x", "conflict_resolver": []interface{}{"prog", "--x"}, "conflict_resolver_timeout": "30s"}
	if err := action.Validate(ok); err != nil {
		t.Errorf("parâmetros válidos recusados: %v", err)
	}
	for _, bad := range []map[string]interface{}{
		{"target": "/tmp/x", "conflict_resolver": "prog"},
		{"target": "/tmp/x", "conflict_resolver": []interface{}{""}},
		{"target": "/tmp/x", "conflict_resolver_timeout": "depressa"},
		{"target": "/tmp/x", "conflict_resolver_timeout": "-1s"},
	} {
		if err := action.Validate(bad); err == nil {
			t.Errorf("parâmetros inválidos aceitos: %v", bad)
		}
	}
}

func TestCleanExtraPath(t *testing.T) {
	for _, good := range []string{"nota (conflito).md", "pasta/sub/x.md"} {
		if _, err := cleanExtraPath(good); err != nil {
			t.Errorf("%q recusado: %v", good, err)
		}
	}
	for _, bad := range []string{"", "/abs.md", "../fora.md", "a/../../b.md", `a\b.md`, "a//b.md", "./a.md"} {
		if _, err := cleanExtraPath(bad); err == nil {
			t.Errorf("%q aceito", bad)
		}
	}
}
