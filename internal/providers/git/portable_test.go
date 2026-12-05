package git

import (
	"strings"
	"testing"
)

// Issue #7: cada classe de caminho que o Git for Windows recusa no checkout.
func TestWindowsPathProblem(t *testing.T) {
	cases := []struct {
		path string
		want string // trecho esperado no motivo; "" = caminho válido
	}{
		// válidos
		{"notas/Valor da Execução.md", ""},
		{" começa com espaço.md", ""},
		{"pasta.com.pontos/arquivo.md", ""},
		{"CONSOLE.md", ""},
		{"com10.md", ""},
		{"Atualização (v2) – final!.md", ""},

		// espaço ou ponto no fim de qualquer componente (o caso de 2026-11-21)
		{"Valor da Execução / Cálculo / Atualização.md", "'Valor da Execução ' termina em espaço"},
		{"nota.md ", "termina em espaço"},
		{"pasta./nota.md", "'pasta.' termina em ponto"},
		{"nota.", "termina em ponto"},

		// caracteres reservados
		{"Reunião: pauta.md", "caractere reservado ':'"},
		{"a<b.md", "'<'"},
		{"a>b.md", "'>'"},
		{`diz "oi".md`, `'"'`},
		{"a|b.md", "'|'"},
		{"por quê?.md", "'?'"},
		{"todos*.md", "'*'"},
		{`a\b.md`, `'\'`},
		{"tab\there.md", "caractere de controle (0x09)"},

		// nomes de dispositivo, com ou sem extensão, qualquer caixa
		{"CON", "nome reservado 'CON'"},
		{"notas/con.md", "nome reservado 'CON'"},
		{"Aux.tar.gz", "nome reservado 'AUX'"},
		{"nul/arquivo.md", "nome reservado 'NUL'"},
		{"COM1.txt", "'COM1'"},
		{"lpt9", "'LPT9'"},
		{"PRN .md", "'PRN'"},
	}

	for _, c := range cases {
		t.Run(c.path, func(t *testing.T) {
			got := windowsPathProblem(c.path)
			if c.want == "" {
				if got != "" {
					t.Errorf("caminho válido rejeitado: %s", got)
				}
				return
			}
			if !strings.Contains(got, c.want) {
				t.Errorf("motivo = %q, esperava conter %q", got, c.want)
			}
		})
	}
}
