package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const yamleditFixture = `# cabeçalho
version: 1
daemon:
  # nível de log
  log_level: "info" # comentário à direita
watchers:
  - name: "a"
    path: "~/a"
    ignore:
      - ".git/**" # mantém
      - "**/*.tmp"
  - name: "b"
    path: "~/b"
pipelines:
  sync:
    timeout: "120s"
    steps:
      # primeiro
      - action: "git.add"
      - action: "git.commit"
      - action: "git.push"
`

func mustDoc(t *testing.T) *yaml.Node {
	t.Helper()
	doc, err := ParseDocument([]byte(yamleditFixture))
	if err != nil {
		t.Fatalf("ParseDocument: %v", err)
	}
	return doc
}

func mustEncode(t *testing.T, doc *yaml.Node) string {
	t.Helper()
	out, err := EncodeDocument(doc)
	if err != nil {
		t.Fatalf("EncodeDocument: %v", err)
	}
	return string(out)
}

func TestNodePathString(t *testing.T) {
	p := NodePath{"pipelines", "sync", "steps", 2, "params"}
	if got := p.String(); got != "pipelines.sync.steps[2].params" {
		t.Fatalf("String() = %q", got)
	}
}

func TestSetScalarKeepsCommentsAndStyle(t *testing.T) {
	doc := mustDoc(t)
	if err := SetScalar(doc, NodePath{"daemon", "log_level"}, "debug", ScalarString); err != nil {
		t.Fatal(err)
	}
	out := mustEncode(t, doc)
	for _, want := range []string{"# cabeçalho", "# nível de log", `log_level: "debug"`, "# comentário à direita"} {
		if !strings.Contains(out, want) {
			t.Errorf("saída sem %q:\n%s", want, out)
		}
	}
}

func TestSetScalarCreatesIntermediateMaps(t *testing.T) {
	doc := mustDoc(t)
	if err := SetScalar(doc, NodePath{"notifications", "enabled"}, "true", ScalarBool); err != nil {
		t.Fatal(err)
	}
	if err := SetScalar(doc, NodePath{"daemon", "max_concurrent_pipelines"}, "3", ScalarInt); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadBytes([]byte(mustEncode(t, doc)), false)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Notifications.Enabled || cfg.Daemon.MaxConcurrentPipelines != 3 {
		t.Fatalf("valores não gravados: %+v %+v", cfg.Notifications, cfg.Daemon)
	}
}

func TestSetScalarRejectsBadKinds(t *testing.T) {
	doc := mustDoc(t)
	if err := SetScalar(doc, NodePath{"notifications", "enabled"}, "sim", ScalarBool); err == nil {
		t.Error("esperava erro para booleano inválido")
	}
	if err := SetScalar(doc, NodePath{"daemon", "max_concurrent_pipelines"}, "2x", ScalarInt); err == nil {
		t.Error("esperava erro para inteiro inválido")
	}
}

func TestSetScalarInsideSequenceItem(t *testing.T) {
	doc := mustDoc(t)
	idx := FindSeqItemByKey(doc, NodePath{"watchers"}, "name", "b")
	if idx != 1 {
		t.Fatalf("FindSeqItemByKey = %d", idx)
	}
	if err := SetScalar(doc, NodePath{"watchers", idx, "pull_interval"}, "1m", ScalarString); err != nil {
		t.Fatal(err)
	}
	if err := SetScalar(doc, NodePath{"pipelines", "sync", "steps", 1, "params", "message"}, "msg", ScalarString); err != nil {
		t.Fatal(err)
	}
	out := mustEncode(t, doc)
	if !strings.Contains(out, `pull_interval: "1m"`) || !strings.Contains(out, `message: "msg"`) {
		t.Fatalf("saída inesperada:\n%s", out)
	}
	if err := SetScalar(doc, NodePath{"watchers", 9, "path"}, "x", ScalarString); err == nil {
		t.Error("esperava erro para índice fora da lista")
	}
}

func TestSetSeqPreservesCommentsOfKeptItems(t *testing.T) {
	doc := mustDoc(t)
	path := NodePath{"watchers", 0, "ignore"}
	if err := SetSeq(doc, path, []string{".git/**", "**/.DS_Store"}); err != nil {
		t.Fatal(err)
	}
	out := mustEncode(t, doc)
	if !strings.Contains(out, "# mantém") {
		t.Errorf("comentário do item mantido se perdeu:\n%s", out)
	}
	if strings.Contains(out, "**/*.tmp") || !strings.Contains(out, "**/.DS_Store") {
		t.Errorf("lista não substituída:\n%s", out)
	}
}

func TestInsertMapItemRefusesExistingKey(t *testing.T) {
	doc := mustDoc(t)
	empty := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if err := InsertMapItem(doc, NodePath{"pipelines"}, "sync", empty); err == nil {
		t.Fatal("esperava erro para chave repetida")
	}
	if err := InsertMapItem(doc, NodePath{"pipelines"}, "outro", empty); err != nil {
		t.Fatal(err)
	}
	keys := MapKeys(doc, NodePath{"pipelines"})
	if strings.Join(keys, ",") != "sync,outro" {
		t.Fatalf("MapKeys = %v", keys)
	}
}

func TestDeleteAt(t *testing.T) {
	doc := mustDoc(t)
	if err := DeleteAt(doc, NodePath{"watchers", 0}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteAt(doc, NodePath{"daemon", "log_level"}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteAt(doc, NodePath{"daemon", "nao_existe"}); err == nil {
		t.Error("esperava erro para chave inexistente")
	}
	if FindSeqItemByKey(doc, NodePath{"watchers"}, "name", "a") != -1 {
		t.Error("watcher 'a' continua na lista")
	}
	if Lookup(doc, NodePath{"daemon", "log_level"}) != nil {
		t.Error("log_level continua no mapa")
	}
}

func TestMoveSeqItemCarriesComments(t *testing.T) {
	doc := mustDoc(t)
	steps := NodePath{"pipelines", "sync", "steps"}
	if err := MoveSeqItem(doc, steps, 0, 2); err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, it := range Lookup(doc, steps).Content {
		actions = append(actions, mappingValue(it, "action").Value)
	}
	if got := strings.Join(actions, ","); got != "git.commit,git.push,git.add" {
		t.Fatalf("ordem = %s", got)
	}
	out := mustEncode(t, doc)
	if !strings.Contains(out, "# primeiro") {
		t.Errorf("comentário do passo movido se perdeu:\n%s", out)
	}
	if err := MoveSeqItem(doc, steps, 0, 3); err == nil {
		t.Error("esperava erro para posição fora da lista")
	}
}

func TestParseDocumentEmptyAndInvalid(t *testing.T) {
	doc, err := ParseDocument(nil)
	if err != nil {
		t.Fatalf("documento vazio: %v", err)
	}
	if err := SetScalar(doc, NodePath{"version"}, "1", ScalarInt); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseDocument([]byte("- a\n- b\n")); err == nil {
		t.Error("esperava erro para raiz que não é mapa")
	}
}

func TestRenameMapKey(t *testing.T) {
	doc := mustDoc(t)
	if err := RenameMapKey(doc, NodePath{"pipelines"}, "sync", "git"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(MapKeys(doc, NodePath{"pipelines"}), ",") != "git" {
		t.Fatalf("chaves = %v", MapKeys(doc, NodePath{"pipelines"}))
	}
	if Lookup(doc, NodePath{"pipelines", "git", "timeout"}) == nil {
		t.Error("valor não acompanhou a chave renomeada")
	}
	if err := RenameMapKey(doc, NodePath{"pipelines"}, "nao", "x"); err == nil {
		t.Error("esperava erro para chave inexistente")
	}
	_ = InsertMapItem(doc, NodePath{"pipelines"}, "outro", &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"})
	if err := RenameMapKey(doc, NodePath{"pipelines"}, "git", "outro"); err == nil {
		t.Error("esperava erro para destino existente")
	}
}
