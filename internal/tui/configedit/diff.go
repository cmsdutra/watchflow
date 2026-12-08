package configedit

import (
	"fmt"
	"strings"
)

// diffLine é uma linha do diff mostrado antes de salvar.
type diffLine struct {
	// op é ' ' (contexto), '-' (removida), '+' (adicionada) ou '@' (cabeçalho
	// de trecho).
	op   byte
	text string
}

// diffContext é quantas linhas inalteradas aparecem em volta de cada mudança.
const diffContext = 2

// lineDiff compara a e b linha a linha (LCS) e devolve só os trechos
// alterados, com contexto. O config.yaml tem algumas centenas de linhas, então
// a tabela O(n·m) é pequena.
func lineDiff(a, b string) []diffLine {
	la, lb := splitLines(a), splitLines(b)
	n, m := len(la), len(lb)

	// lcs[i][j] = tamanho da maior subsequência comum de la[i:] e lb[j:].
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if la[i] == lb[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}

	type op struct {
		kind byte
		text string
		// line é o número (1-based) da linha no arquivo novo, ou no antigo
		// para remoções.
		line int
	}
	var ops []op
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && la[i] == lb[j]:
			ops = append(ops, op{' ', la[i], j + 1})
			i++
			j++
		case i < n && (j == m || lcs[i+1][j] >= lcs[i][j+1]):
			// No empate, a remoção vem antes da adição, como no diff unificado.
			ops = append(ops, op{'-', la[i], j + 1})
			i++
		default:
			ops = append(ops, op{'+', lb[j], j + 1})
			j++
		}
	}

	// Marca as linhas a exibir: cada mudança e o contexto em volta.
	show := make([]bool, len(ops))
	for k, o := range ops {
		if o.kind == ' ' {
			continue
		}
		for c := max(0, k-diffContext); c <= min(len(ops)-1, k+diffContext); c++ {
			show[c] = true
		}
	}

	var out []diffLine
	for k, o := range ops {
		if !show[k] {
			continue
		}
		if k == 0 || !show[k-1] {
			out = append(out, diffLine{op: '@', text: fmt.Sprintf("linha %d", o.line)})
		}
		out = append(out, diffLine{op: o.kind, text: o.text})
	}
	return out
}

// countHunks conta os trechos alterados de um diff.
func countHunks(lines []diffLine) int {
	n := 0
	for _, l := range lines {
		if l.op == '@' {
			n++
		}
	}
	return n
}

func splitLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
