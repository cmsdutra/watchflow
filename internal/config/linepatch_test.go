package config

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// edit aplica fn ao documento de original e devolve o arquivo gravado com
// PreserveFormatting, além do que o encoder sozinho produziria.
func editPreserving(t *testing.T, original string, fn func(t *testing.T, data []byte) []byte) (string, string) {
	t.Helper()
	doc, err := ParseDocument([]byte(original))
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := EncodeDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	edited := fn(t, []byte(original))
	return string(PreserveFormatting([]byte(original), baseline, edited)), string(edited)
}

const formattedFixture = `# cabeçalho
version: 1

daemon:
  log_level: "info"

notifications:
  enabled: true
  on_success: false   # alinhado
  on_error: true      # em coluna

watchers:
  - name: "a"
    path: "/tmp"

    # janela
    debounce: "15s"
    pipelines: ["p"]

# pipelines
pipelines:
  p:
    steps:
      - action: "git.add"
`

func setScalar(path NodePath, v string, kind ScalarKind) func(*testing.T, []byte) []byte {
	return func(t *testing.T, data []byte) []byte {
		doc, err := ParseDocument(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := SetScalar(doc, path, v, kind); err != nil {
			t.Fatal(err)
		}
		out, err := EncodeDocument(doc)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
}

func TestPreserveFormattingChangesOnlyEditedLine(t *testing.T) {
	got, _ := editPreserving(t, formattedFixture, setScalar(NodePath{"watchers", 0, "debounce"}, "30s", ScalarString))
	want := strings.Replace(formattedFixture, `debounce: "15s"`, `debounce: "30s"`, 1)
	if got != want {
		t.Fatalf("resultado difere do original com uma linha trocada:\n%s", got)
	}
}

func TestPreserveFormattingKeepsAlignmentOfUntouchedComments(t *testing.T) {
	got, encoderOnly := editPreserving(t, formattedFixture, setScalar(NodePath{"daemon", "log_level"}, "debug", ScalarString))
	if !strings.Contains(got, "on_success: false   # alinhado") {
		t.Errorf("alinhamento perdido:\n%s", got)
	}
	if strings.Contains(encoderOnly, "on_success: false   # alinhado") {
		t.Fatal("pré-condição: o encoder sozinho deveria desalinhar (senão o teste não prova nada)")
	}
	if strings.Count(got, "\n\n") != strings.Count(formattedFixture, "\n\n") {
		t.Errorf("linhas em branco mudaram:\n%s", got)
	}
}

func TestPreserveFormattingAddAndRemoveWatcher(t *testing.T) {
	add := func(t *testing.T, data []byte) []byte {
		out, err := AddWatcherYAML(data, WatcherConfig{Name: "b", Path: "/tmp", Pipelines: []string{"p"}})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	got, _ := editPreserving(t, formattedFixture, add)
	if !strings.Contains(got, "\n\n# pipelines\npipelines:") {
		t.Errorf("o watcher novo deveria entrar antes da linha em branco que separa as seções:\n%s", got)
	}
	if !strings.Contains(got, `name: "b"`) || !strings.Contains(got, "# em coluna") {
		t.Fatalf("resultado inesperado:\n%s", got)
	}

	remove := func(t *testing.T, data []byte) []byte {
		out, err := RemoveWatcherYAML(data, "b")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	back, _ := editPreserving(t, got, remove)
	if back != formattedFixture {
		t.Fatalf("adicionar e remover deveria devolver o arquivo original:\n%s", back)
	}
}

func TestPreserveFormattingCRLF(t *testing.T) {
	crlf := strings.ReplaceAll(formattedFixture, "\n", "\r\n")
	got, _ := editPreserving(t, crlf, setScalar(NodePath{"watchers", 0, "debounce"}, "30s", ScalarString))
	want := strings.Replace(crlf, `debounce: "15s"`, `debounce: "30s"`, 1)
	if got != want {
		t.Fatalf("quebras CRLF não preservadas:\n%q", got)
	}
}

func TestPreserveFormattingFallsBackWhenUnsure(t *testing.T) {
	// baseline que não corresponde ao original: nada pode ser associado com
	// segurança, então vale o conteúdo do encoder.
	edited := []byte("version: 1\n")
	got := PreserveFormatting([]byte("a: 1\n"), []byte("b: 2\n"), edited)
	if string(got) != string(edited) {
		t.Fatalf("esperava o fallback para o encoder, veio %q", got)
	}
}

// TestPreserveFormattingOnCanonicalExample usa o exemplo distribuído, que é
// fortemente comentado e alinhado: várias edições seguidas não podem mexer
// em nada além das linhas editadas.
func TestPreserveFormattingOnCanonicalExample(t *testing.T) {
	data, err := os.ReadFile("../../configs/watchflow.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	original := string(data)

	got, _ := editPreserving(t, original, setScalar(NodePath{"notifications", "on_success"}, "true", ScalarBool))
	// A linha editada mantém o comentário à direita na coluna original.
	want := strings.Replace(original, "on_success: false   #", "on_success: true    #", 1)
	if got != want {
		t.Fatalf("diferença além da linha editada:\n%s", lineDiffForTest(want, got))
	}
}

func lineDiffForTest(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	var out []string
	for i := 0; i < len(al) || i < len(bl); i++ {
		var x, y string
		if i < len(al) {
			x = al[i]
		}
		if i < len(bl) {
			y = bl[i]
		}
		if x != y {
			out = append(out, "- "+x, "+ "+y)
		}
	}
	return strings.Join(out, "\n")
}

// scalarLeaves devolve o caminho de todos os escalares de valor do documento.
func scalarLeaves(n *yaml.Node, path NodePath, out *[]NodePath) {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			scalarLeaves(c, path, out)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			scalarLeaves(n.Content[i+1], path.Child(n.Content[i].Value), out)
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			scalarLeaves(c, path.Child(i), out)
		}
	case yaml.ScalarNode:
		*out = append(*out, append(NodePath(nil), path...))
	}
}

// assertEveryScalarEditTouchesOneLine troca, um por vez, o valor de cada
// escalar de data e confere que o arquivo gravado difere do original em
// exatamente uma linha.
func assertEveryScalarEditTouchesOneLine(t *testing.T, data []byte) {
	t.Helper()
	doc, err := ParseDocument(data)
	if err != nil {
		t.Fatal(err)
	}
	var leaves []NodePath
	scalarLeaves(doc, nil, &leaves)
	if len(leaves) < 10 {
		t.Fatalf("poucos escalares (%d): fixture inesperada", len(leaves))
	}
	origLines := strings.Split(string(data), "\n")
	for _, p := range leaves {
		got, _ := editPreserving(t, string(data), setScalar(p, "zz-editado", ScalarString))
		gotLines := strings.Split(got, "\n")
		if len(gotLines) != len(origLines) {
			t.Errorf("%s: número de linhas mudou (%d → %d)", p, len(origLines), len(gotLines))
			continue
		}
		changed := 0
		for i := range origLines {
			if origLines[i] != gotLines[i] {
				changed++
			}
		}
		if changed != 1 {
			t.Errorf("%s: %d linhas mudaram:\n%s", p, changed, lineDiffForTest(string(data), got))
		}
	}
}

func TestPreserveFormattingEveryScalarOfCanonicalExample(t *testing.T) {
	data, err := os.ReadFile("../../configs/watchflow.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	assertEveryScalarEditTouchesOneLine(t, data)
}

// WATCHFLOW_FORMAT_FIXTURE aponta para um config real a conferir (opcional,
// só para verificação manual; o arquivo não é alterado).
func TestPreserveFormattingEveryScalarOfExternalFixture(t *testing.T) {
	path := os.Getenv("WATCHFLOW_FORMAT_FIXTURE")
	if path == "" {
		t.Skip("WATCHFLOW_FORMAT_FIXTURE não definido")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	assertEveryScalarEditTouchesOneLine(t, data)
}
