package config

import (
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Este arquivo reúne as operações genéricas sobre a árvore de nós do yaml.v3
// usadas por quem edita o config.yaml (CLI e modo Configuração da TUI).
//
// Toda edição muda a árvore de nós, nunca a struct Config: converter a struct
// de volta para YAML apagaria os comentários do arquivo, que é a documentação
// de referência do usuário. Os nós que não são tocados mantêm comentários,
// estilo de aspas e ordem das chaves.

// NodePath endereça um nó dentro do documento. Cada elemento é uma chave de
// mapa (string) ou um índice de sequência (int).
type NodePath []any

// String devolve o caminho em notação legível, ex.: pipelines.sync.steps[2].params.
func (p NodePath) String() string {
	var b strings.Builder
	for _, el := range p {
		switch v := el.(type) {
		case int:
			b.WriteString("[" + strconv.Itoa(v) + "]")
		case string:
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(v)
		}
	}
	return b.String()
}

// Child devolve uma cópia de p com el acrescentado ao final.
func (p NodePath) Child(el any) NodePath {
	out := make(NodePath, len(p), len(p)+1)
	copy(out, p)
	return append(out, el)
}

// ParseDocument decodifica data e devolve o nó de documento. O conteúdo do
// documento (Content[0]) precisa ser um mapa.
func ParseDocument(data []byte) (*yaml.Node, error) {
	doc := &yaml.Node{}
	if err := yaml.Unmarshal(data, doc); err != nil {
		return nil, fmt.Errorf("sintaxe YAML inválida: %w", err)
	}
	if doc.Kind == 0 {
		// Arquivo vazio: começa um documento com um mapa vazio.
		doc.Kind = yaml.DocumentNode
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("estrutura de configuração inesperada: raiz não é um mapa")
	}
	return doc, nil
}

// EncodeDocument serializa a árvore com a indentação adotada pelo projeto.
func EncodeDocument(doc *yaml.Node) ([]byte, error) {
	return encodeNode(doc)
}

// rootMap devolve o mapa raiz a partir de um nó de documento ou do próprio mapa.
func rootMap(n *yaml.Node) *yaml.Node {
	if n != nil && n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		return n.Content[0]
	}
	return n
}

// Lookup devolve o nó em path, ou nil se algum trecho do caminho não existir.
func Lookup(doc *yaml.Node, path NodePath) *yaml.Node {
	cur := rootMap(doc)
	for _, el := range path {
		if cur == nil {
			return nil
		}
		cur = resolveAlias(cur)
		switch v := el.(type) {
		case string:
			cur = mappingValue(cur, v)
		case int:
			if cur.Kind != yaml.SequenceNode || v < 0 || v >= len(cur.Content) {
				return nil
			}
			cur = cur.Content[v]
		default:
			return nil
		}
	}
	return cur
}

func resolveAlias(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// ensureParent percorre path criando mapas intermediários que faltem, e devolve
// o mapa ou sequência que deve conter o último elemento. Índices de sequência
// precisam já existir: criar posições no meio de uma lista não faz sentido.
func ensureParent(doc *yaml.Node, path NodePath) (*yaml.Node, error) {
	if len(path) == 0 {
		return nil, fmt.Errorf("caminho vazio")
	}
	cur := rootMap(doc)
	for i, el := range path[:len(path)-1] {
		cur = resolveAlias(cur)
		switch v := el.(type) {
		case string:
			if cur.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("'%s' não é um mapa", path[:i].String())
			}
			next := mappingValue(cur, v)
			if next == nil || isNull(next) {
				created := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
				if _, ok := path[i+1].(int); ok {
					created = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
				}
				if next == nil {
					cur.Content = append(cur.Content, plainKey(v), created)
				} else {
					*next = *created
					created = next
				}
				next = created
			}
			cur = next
		case int:
			if cur.Kind != yaml.SequenceNode || v < 0 || v >= len(cur.Content) {
				return nil, fmt.Errorf("índice %d fora de '%s'", v, path[:i].String())
			}
			cur = cur.Content[v]
		default:
			return nil, fmt.Errorf("elemento de caminho inválido: %v", el)
		}
	}
	return resolveAlias(cur), nil
}

func isNull(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && (n.Tag == "!!null" || (n.Tag == "" && n.Value == ""))
}

// setAt grava value na posição final de path, preservando os comentários do
// nó substituído.
func setAt(doc *yaml.Node, path NodePath, value *yaml.Node) error {
	parent, err := ensureParent(doc, path)
	if err != nil {
		return err
	}
	switch last := path[len(path)-1].(type) {
	case string:
		if parent.Kind != yaml.MappingNode {
			return fmt.Errorf("'%s' não é um mapa", path[:len(path)-1].String())
		}
		if old := mappingValue(parent, last); old != nil {
			copyComments(value, old)
			*old = *value
			return nil
		}
		parent.Content = append(parent.Content, plainKey(last), value)
	case int:
		if parent.Kind != yaml.SequenceNode || last < 0 || last >= len(parent.Content) {
			return fmt.Errorf("índice %d fora de '%s'", last, path[:len(path)-1].String())
		}
		copyComments(value, parent.Content[last])
		parent.Content[last] = value
	default:
		return fmt.Errorf("elemento de caminho inválido: %v", last)
	}
	return nil
}

func copyComments(dst, src *yaml.Node) {
	if dst.HeadComment == "" {
		dst.HeadComment = src.HeadComment
	}
	if dst.LineComment == "" {
		dst.LineComment = src.LineComment
	}
	if dst.FootComment == "" {
		dst.FootComment = src.FootComment
	}
}

// ScalarKind diz como um escalar deve ser escrito no YAML.
type ScalarKind int

const (
	// ScalarString grava entre aspas duplas, como no exemplo canônico.
	ScalarString ScalarKind = iota
	// ScalarBool grava true/false sem aspas.
	ScalarBool
	// ScalarInt grava um inteiro sem aspas.
	ScalarInt
)

// SetScalar grava um escalar em path, criando os mapas intermediários que
// faltarem. Se já houver um escalar de string ali, o estilo de aspas é mantido.
func SetScalar(doc *yaml.Node, path NodePath, value string, kind ScalarKind) error {
	n := &yaml.Node{Kind: yaml.ScalarNode, Value: value}
	switch kind {
	case ScalarBool:
		if value != "true" && value != "false" {
			return fmt.Errorf("'%s' não é um booleano", value)
		}
		n.Tag = "!!bool"
	case ScalarInt:
		if _, err := strconv.Atoi(value); err != nil {
			return fmt.Errorf("'%s' não é um inteiro", value)
		}
		n.Tag = "!!int"
	default:
		n.Tag = "!!str"
		n.Style = yaml.DoubleQuotedStyle
		if old := Lookup(doc, path); old != nil && old.Kind == yaml.ScalarNode && old.Tag == "!!str" {
			n.Style = old.Style
		}
	}
	return setAt(doc, path, n)
}

// SetSeq grava uma lista de strings em path, substituindo a existente.
// Comentários de itens que continuam na lista (mesmo valor) são preservados.
func SetSeq(doc *yaml.Node, path NodePath, items []string) error {
	seq := strSeqNode(items)
	if old := Lookup(doc, path); old != nil && old.Kind == yaml.SequenceNode {
		byValue := make(map[string]*yaml.Node, len(old.Content))
		for _, it := range old.Content {
			if it.Kind == yaml.ScalarNode {
				byValue[it.Value] = it
			}
		}
		for i, it := range seq.Content {
			if prev, ok := byValue[it.Value]; ok {
				seq.Content[i] = prev
				delete(byValue, it.Value)
			}
		}
		seq.Style = old.Style
	}
	return setAt(doc, path, seq)
}

// SetNode grava um nó arbitrário em path (usado para valores compostos).
func SetNode(doc *yaml.Node, path NodePath, value *yaml.Node) error {
	return setAt(doc, path, value)
}

// InsertMapItem acrescenta key: value ao mapa em path. Falha se a chave já
// existir, para que uma inserção nunca sobrescreva algo sem aviso.
func InsertMapItem(doc *yaml.Node, path NodePath, key string, value *yaml.Node) error {
	m := Lookup(doc, path)
	if m == nil {
		if err := setAt(doc, path, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}); err != nil {
			return err
		}
		m = Lookup(doc, path)
	}
	m = resolveAlias(m)
	if m.Kind != yaml.MappingNode {
		return fmt.Errorf("'%s' não é um mapa", path.String())
	}
	if mappingValue(m, key) != nil {
		return fmt.Errorf("'%s' já existe em '%s'", key, path.String())
	}
	m.Content = append(m.Content, plainKey(key), value)
	return nil
}

// AppendSeqItem acrescenta value ao final da sequência em path, criando-a se
// não existir.
func AppendSeqItem(doc *yaml.Node, path NodePath, value *yaml.Node) error {
	seq := Lookup(doc, path)
	if seq == nil || isNull(seq) {
		if err := setAt(doc, path, &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}); err != nil {
			return err
		}
		seq = Lookup(doc, path)
	}
	seq = resolveAlias(seq)
	if seq.Kind != yaml.SequenceNode {
		return fmt.Errorf("'%s' não é uma lista", path.String())
	}
	seq.Content = append(seq.Content, value)
	return nil
}

// DeleteAt remove a chave ou o item de lista em path. Falha se não existir.
func DeleteAt(doc *yaml.Node, path NodePath) error {
	if len(path) == 0 {
		return fmt.Errorf("caminho vazio")
	}
	parent := resolveAlias(Lookup(doc, path[:len(path)-1]))
	if parent == nil {
		return fmt.Errorf("'%s' não existe", path.String())
	}
	switch last := path[len(path)-1].(type) {
	case string:
		if parent.Kind != yaml.MappingNode {
			return fmt.Errorf("'%s' não é um mapa", path[:len(path)-1].String())
		}
		for i := 0; i+1 < len(parent.Content); i += 2 {
			if parent.Content[i].Value == last {
				parent.Content = append(parent.Content[:i], parent.Content[i+2:]...)
				return nil
			}
		}
	case int:
		if parent.Kind == yaml.SequenceNode && last >= 0 && last < len(parent.Content) {
			parent.Content = append(parent.Content[:last], parent.Content[last+1:]...)
			return nil
		}
	}
	return fmt.Errorf("'%s' não existe", path.String())
}

// MoveSeqItem move o item da posição from para a posição to na sequência em
// path, deslocando os demais. Os comentários acompanham o item.
func MoveSeqItem(doc *yaml.Node, path NodePath, from, to int) error {
	seq := resolveAlias(Lookup(doc, path))
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return fmt.Errorf("'%s' não é uma lista", path.String())
	}
	n := len(seq.Content)
	if from < 0 || from >= n || to < 0 || to >= n {
		return fmt.Errorf("posição fora da lista '%s' (%d itens)", path.String(), n)
	}
	if from == to {
		return nil
	}
	item := seq.Content[from]
	rest := append(seq.Content[:from:from], seq.Content[from+1:]...)
	out := make([]*yaml.Node, 0, n)
	out = append(out, rest[:to]...)
	out = append(out, item)
	out = append(out, rest[to:]...)
	seq.Content = out
	return nil
}

// RenameMapKey troca a chave from por to no mapa em path, mantendo a posição,
// o valor e os comentários. Falha se from não existir ou to já existir.
func RenameMapKey(doc *yaml.Node, path NodePath, from, to string) error {
	m := resolveAlias(Lookup(doc, path))
	if m == nil || m.Kind != yaml.MappingNode {
		return fmt.Errorf("'%s' não é um mapa", path.String())
	}
	if from == to {
		return nil
	}
	if mappingValue(m, to) != nil {
		return fmt.Errorf("'%s' já existe em '%s'", to, path.String())
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == from {
			m.Content[i].Value = to
			return nil
		}
	}
	return fmt.Errorf("'%s' não existe em '%s'", from, path.String())
}

// FindSeqItemByKey devolve o índice do primeiro mapa da sequência em path cujo
// campo key vale value, ou -1. Usado para achar um watcher pelo nome.
func FindSeqItemByKey(doc *yaml.Node, path NodePath, key, value string) int {
	seq := resolveAlias(Lookup(doc, path))
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return -1
	}
	for i, item := range seq.Content {
		if v := mappingValue(resolveAlias(item), key); v != nil && v.Value == value {
			return i
		}
	}
	return -1
}

// MapKeys devolve as chaves do mapa em path, na ordem do arquivo.
func MapKeys(doc *yaml.Node, path NodePath) []string {
	m := resolveAlias(Lookup(doc, path))
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	keys := make([]string, 0, len(m.Content)/2)
	for i := 0; i+1 < len(m.Content); i += 2 {
		keys = append(keys, m.Content[i].Value)
	}
	return keys
}
