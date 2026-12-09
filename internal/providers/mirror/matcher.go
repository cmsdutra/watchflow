package mirror

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/gobwas/glob"
)

// builtInExcludes são sempre ignorados para proteger metadados do Git e
// arquivos temporários do próprio WatchFlow.
var builtInExcludes = []string{
	".git",
	".git/**",
	"**/.git",
	"**/.git/**",
	".watchflow-tmp-*",
	"**/.watchflow-tmp-*",
	".watchflow-copy-*",
	"**/.watchflow-copy-*",
}

// Matcher decide quais arquivos relativos (com separador '/') participam do
// espelhamento e quais diretórios podem ser podados inteiramente na varredura.
type Matcher struct {
	includes []*glob.Pattern
	excludes []*glob.Pattern
}

// NewMatcher compila as regras include/exclude junto às exclusões internas e ao
// manifesto (stateFileRels: caminhos do manifesto relativos às raízes espelhadas).
func NewMatcher(includePatterns, excludePatterns []string, stateFileRels ...string) (*Matcher, error) {
	inc, err := compilePatterns(includePatterns)
	if err != nil {
		return nil, fmt.Errorf("padrão 'include' inválido: %w", err)
	}

	allExcludes := make([]string, 0, len(builtInExcludes)+len(excludePatterns)+len(stateFileRels))
	allExcludes = append(allExcludes, builtInExcludes...)
	allExcludes = append(allExcludes, excludePatterns...)
	for _, rel := range stateFileRels {
		if rel != "" {
			allExcludes = append(allExcludes, filepath.ToSlash(filepath.Clean(rel)))
		}
	}

	exc, err := compilePatterns(allExcludes)
	if err != nil {
		return nil, fmt.Errorf("padrão 'exclude' inválido: %w", err)
	}

	return &Matcher{
		includes: inc,
		excludes: exc,
	}, nil
}

// compilePatterns compila padrões glob com separador '/'. Quando um padrão
// começa com '**/' (ex.: '**/*.md'), também compila o sufixo ('*.md') para que
// arquivos na raiz do diretório casem como o usuário espera.
func compilePatterns(patterns []string) ([]*glob.Pattern, error) {
	seen := make(map[string]bool)
	compiled := make([]*glob.Pattern, 0, len(patterns))

	add := func(p string) error {
		if p == "" || seen[p] {
			return nil
		}
		seen[p] = true
		g, err := glob.Compile(p, '/')
		if err != nil {
			return fmt.Errorf("'%s': %w", p, err)
		}
		compiled = append(compiled, g)
		return nil
	}

	for _, raw := range patterns {
		norm := strings.TrimSpace(filepath.ToSlash(raw))
		norm = strings.TrimPrefix(norm, "./")
		if norm == "" {
			continue
		}
		if err := add(norm); err != nil {
			return nil, err
		}
		// '**/foo' deve casar também 'foo' diretamente na raiz.
		if strings.HasPrefix(norm, "**/") {
			if err := add(strings.TrimPrefix(norm, "**/")); err != nil {
				return nil, err
			}
		}
	}

	return compiled, nil
}

// MatchFile informa se o arquivo relativo (com '/') deve participar do espelho.
func (m *Matcher) MatchFile(relPath string) bool {
	norm := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(relPath)), "./")
	if norm == "" || norm == "." {
		return false
	}

	for _, g := range m.excludes {
		if g.Match(norm) {
			return false
		}
	}

	if len(m.includes) == 0 {
		return true
	}

	for _, g := range m.includes {
		if g.Match(norm) {
			return true
		}
	}
	return false
}

// ShouldSkipDir informa se um diretório inteiro (e todo o seu conteúdo) está
// excluído, permitindo podá-lo durante filepath.WalkDir sem abrir arquivos nele.
func (m *Matcher) ShouldSkipDir(relDir string) bool {
	norm := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(relDir)), "./")
	if norm == "" || norm == "." {
		return false
	}

	probe := norm + "/__probe__"
	for _, g := range m.excludes {
		if g.Match(norm) || g.Match(probe) {
			return true
		}
	}
	return false
}
