package config

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"
)

// O encoder de nós do yaml.v3 preserva comentários e estilo de aspas, mas
// reescreve o arquivo inteiro: some com as linhas em branco entre seções e
// realinha os comentários à direita. Gravar o resultado dele direto faria a
// primeira edição pela CLI ou pela TUI reformatar o config.yaml do usuário.
//
// PreserveFormatting contorna isso aplicando no arquivo original só as
// linhas que mudaram. Ela compara três versões:
//
//	original  o arquivo como está no disco;
//	baseline  o original reserializado pelo encoder (sem nenhuma edição);
//	edited    o documento editado, reserializado pelo mesmo encoder.
//
// baseline e edited saem do mesmo encoder, então o diff entre os dois contém
// só as mudanças reais. Cada linha de baseline é associada à linha do
// original de que veio (a diferença entre elas é só de espaçamento), e as
// mudanças são aplicadas sobre o original. As linhas não tocadas ficam como
// estavam.

// PreserveFormatting devolve o original com as mudanças de baseline → edited
// aplicadas linha a linha. Se o resultado não for equivalente a edited (ou se
// alguma linha não puder ser associada), devolve edited: na dúvida, vale o
// conteúdo correto, mesmo reformatado.
func PreserveFormatting(original, baseline, edited []byte) []byte {
	patched, ok := patchLines(original, baseline, edited)
	if !ok {
		return edited
	}
	doc, err := ParseDocument(patched)
	if err != nil {
		return edited
	}
	reencoded, err := EncodeDocument(doc)
	if err != nil || !bytes.Equal(reencoded, edited) {
		return edited
	}
	return patched
}

// KeepFormatting aplica PreserveFormatting a uma edição de original cujo
// resultado, já passado pelo encoder, é edited. O baseline é calculado aqui.
// Se original não puder ser lido como YAML, devolve edited.
func KeepFormatting(original, edited []byte) []byte {
	if len(bytes.TrimSpace(original)) == 0 {
		return edited
	}
	doc, err := ParseDocument(original)
	if err != nil {
		return edited
	}
	baseline, err := EncodeDocument(doc)
	if err != nil {
		return edited
	}
	return PreserveFormatting(original, baseline, edited)
}

func patchLines(original, baseline, edited []byte) ([]byte, bool) {
	crlf := bytes.Contains(original, []byte("\r\n"))
	orig := splitKeepingEmpty(strings.ReplaceAll(string(original), "\r\n", "\n"))
	base := splitKeepingEmpty(string(baseline))
	next := splitKeepingEmpty(string(edited))

	// 1. Associa cada linha do baseline à linha do original de que veio.
	// Linhas em branco não entram na associação: o encoder as remove ou
	// insere por conta própria, e deixá-las casar entre si pode tirar o par
	// de uma linha de conteúdo. Cada uma vira um marcador que não casa com
	// nada.
	origNorm := make([]string, len(orig))
	for i, l := range orig {
		if origNorm[i] = normalizeLine(l); origNorm[i] == "" {
			origNorm[i] = "\x00o" + strconv.Itoa(i)
		}
	}
	baseNorm := make([]string, len(base))
	for i, l := range base {
		if baseNorm[i] = normalizeLine(l); baseNorm[i] == "" {
			baseNorm[i] = "\x00b" + strconv.Itoa(i)
		}
	}
	baseToOrig := make([]int, len(base))
	for i := range baseToOrig {
		baseToOrig[i] = -1
	}
	for _, p := range lcsPairs(origNorm, baseNorm) {
		baseToOrig[p[1]] = p[0]
	}
	for j, o := range baseToOrig {
		if o < 0 && normalizeLine(base[j]) != "" {
			return nil, false
		}
	}

	// 2. Aplica as operações baseline → edited sobre o original.
	var out []string
	pos := 0 // próxima linha do original ainda não emitida
	emitUntil := func(o int) {
		for ; pos < o; pos++ {
			out = append(out, orig[pos])
		}
	}
	bi, ni := 0, 0
	for _, p := range append(lcsPairs(base, next), [2]int{len(base), len(next)}) {
		// Linhas do baseline entre bi e p[0] foram removidas; do edited entre
		// ni e p[1], adicionadas.
		var removed []string
		for ; bi < p[0]; bi++ {
			if o := baseToOrig[bi]; o >= 0 {
				emitUntil(o)
				removed = append(removed, orig[o])
				pos = o + 1 // pula a linha removida
			}
		}
		for k := 0; ni < p[1]; ni, k = ni+1, k+1 {
			line := next[ni]
			// Uma linha trocada por outra mantém o comentário à direita na
			// coluna em que ele estava.
			if k < len(removed) {
				line = alignComment(line, removed[k])
			}
			out = append(out, line)
		}
		if p[0] == len(base) {
			break
		}
		if o := baseToOrig[p[0]]; o >= 0 {
			emitUntil(o + 1)
		}
		bi, ni = p[0]+1, p[1]+1
	}
	emitUntil(len(orig))

	text := strings.Join(out, "\n")
	if crlf {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	return []byte(text), true
}

// alignComment devolve line com o comentário à direita (" # ...") na mesma
// coluna em que ele aparece em old, se old terminar com o mesmo comentário.
// Caso contrário, devolve line como veio.
func alignComment(line, old string) string {
	idx := strings.LastIndex(line, " # ")
	if idx < 0 {
		return line
	}
	comment := line[idx+1:]
	if !strings.HasSuffix(strings.TrimRight(old, " \t\r"), comment) {
		return line
	}
	oldCol := utf8.RuneCountInString(strings.TrimRight(old, " \t\r")) - utf8.RuneCountInString(comment)
	code := strings.TrimRight(line[:idx], " ")
	gap := oldCol - utf8.RuneCountInString(code)
	if gap < 1 {
		return line
	}
	return code + strings.Repeat(" ", gap) + comment
}

// splitKeepingEmpty divide em linhas preservando a linha final vazia, para
// que o arquivo termine (ou não) com quebra de linha como o original.
func splitKeepingEmpty(s string) []string {
	return strings.Split(s, "\n")
}

// normalizeLine reduz uma linha ao que o encoder preserva: indentação e
// conteúdo, com espaços internos colapsados (é isso que muda no alinhamento
// de comentários à direita). Em linhas que são só comentário a indentação é
// ignorada, porque o encoder move comentários de fim de bloco para a coluna 0.
func normalizeLine(l string) string {
	trimmed := strings.TrimRight(l, " \t\r")
	content := strings.TrimLeft(trimmed, " \t")
	if content == "" {
		return ""
	}
	norm := strings.Join(strings.Fields(content), " ")
	if strings.HasPrefix(content, "#") {
		return norm
	}
	indent := len(trimmed) - len(content)
	return strings.Repeat(" ", indent) + norm
}

// lcsPairs devolve os pares de índices (i em a, j em b) de uma maior
// subsequência comum entre a e b, em ordem.
func lcsPairs(a, b []string) [][2]int {
	n, m := len(a), len(b)
	t := make([][]int, n+1)
	for i := range t {
		t[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				t[i][j] = t[i+1][j+1] + 1
			} else {
				t[i][j] = max(t[i+1][j], t[i][j+1])
			}
		}
	}
	var pairs [][2]int
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			pairs = append(pairs, [2]int{i, j})
			i++
			j++
		case t[i+1][j] >= t[i][j+1]:
			i++
		default:
			j++
		}
	}
	return pairs
}
