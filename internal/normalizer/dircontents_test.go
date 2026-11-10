package normalizer

import (
	"path/filepath"
	"testing"
)

func TestFilterIgnoresDirContents(t *testing.T) {
	base := t.TempDir()
	f, err := NewFilter(base, []string{"**/node_modules", "build/**"})
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		rel  string
		want bool
	}{
		// Padrões que cobrem tudo dentro da pasta: pode deixar de vigiar.
		{".git", true},
		{"sub/repo/.git", true},
		{".git/objects/ab", true},
		{".obsidian/cache", true},
		{".tmp", true},
		{"build", true},
		// Padrão que casa com a pasta, mas não com o conteúdo: continua vigiada,
		// senão os arquivos de dentro deixariam de sincronizar.
		{"web/node_modules", false},
		// Pastas comuns.
		{"notas", false},
		{".obsidian", false},
		{"300_Trabalho/Minutas", false},
		{"meu.git", false},
	}
	for _, c := range cases {
		dir := filepath.Join(base, filepath.FromSlash(c.rel))
		if got := f.IgnoresDirContents(dir); got != c.want {
			t.Errorf("IgnoresDirContents(%q) = %v, esperado %v", c.rel, got, c.want)
		}
	}

	// A raiz e caminhos fora dela nunca são pulados por esta regra.
	if f.IgnoresDirContents(base) {
		t.Error("a raiz não deveria ser considerada ignorada")
	}
	if f.IgnoresDirContents(filepath.Join(filepath.Dir(base), "outra")) {
		t.Error("caminho fora da raiz não deveria ser considerado ignorado")
	}
}
