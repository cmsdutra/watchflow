package config

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gobwas/glob"
)

// Lint aponta problemas que não impedem o daemon de subir mas que quase sempre
// são engano: pipeline que nenhum watcher usa, passos fora da ordem segura e
// pares de espelho (mirror.sync de ida e volta) com regras diferentes em cada
// ponta. Nada aqui é erro: algumas diferenças podem ser intencionais.

// LintKind classifica um aviso.
type LintKind string

const (
	// LintUnusedPipeline marca pipeline declarado que nenhum watcher referencia.
	LintUnusedPipeline LintKind = "pipeline-sem-uso"
	// LintStepOrder marca passo que deveria vir depois de outro e aparece antes.
	LintStepOrder LintKind = "ordem-de-passos"
	// LintMirrorPair marca as duas pontas de um par de espelho que divergem.
	LintMirrorPair LintKind = "par-de-espelho"
	// LintMirrorStateTracked marca manifesto de mirror.sync rastreado pelo git.
	LintMirrorStateTracked LintKind = "manifesto-versionado"
)

// LintWarning é um aviso não bloqueante sobre a configuração.
type LintWarning struct {
	Kind LintKind
	// Path aponta o trecho do documento a que o aviso se refere, para que a
	// TUI leve o cursor até lá.
	Path NodePath
	// Related aponta outros trechos envolvidos (a outra ponta de um par de
	// espelho, por exemplo).
	Related []NodePath
	Message string
}

func (w LintWarning) String() string { return w.Message }

// stepOrderRules lista pares (antes, depois): se 'depois' aparecer antes de
// 'antes' no mesmo pipeline, o pipeline provavelmente está montado errado.
var stepOrderRules = []struct{ first, then, why string }{
	{"git.check_locks", "git.add", "o add pode colidir com uma trava de outro programa"},
	{"git.safe_sync", "git.push", "o push é rejeitado sempre que o remoto tiver avançado"},
}

// mirrorCompared são os parâmetros de mirror.sync comparados entre as duas
// pontas de um par. only_on_local_changes fica de fora: a assimetria (true só
// no cofre principal) é a configuração recomendada.
var mirrorCompared = []string{"include", "exclude", "direction", "delete", "prune_empty_dirs", "conflict_resolver", "conflict_resolver_timeout"}

// Lint devolve os avisos da configuração, em ordem estável. cfg deve ter
// passado por LoadBytes (defaults aplicados).
func Lint(cfg *Config) []LintWarning {
	if cfg == nil {
		return nil
	}
	var out []LintWarning
	out = append(out, lintUnusedPipelines(cfg)...)
	out = append(out, lintStepOrder(cfg)...)
	out = append(out, lintMirrorPairs(cfg)...)
	out = append(out, lintMirrorStateTracked(cfg)...)
	return out
}

func sortedPipelineNames(cfg *Config) []string {
	names := make([]string, 0, len(cfg.Pipelines))
	for name := range cfg.Pipelines {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func lintUnusedPipelines(cfg *Config) []LintWarning {
	used := map[string]bool{}
	for _, w := range cfg.Watchers {
		for _, p := range w.Pipelines {
			used[p] = true
		}
	}
	var out []LintWarning
	for _, name := range sortedPipelineNames(cfg) {
		if !used[name] {
			out = append(out, LintWarning{
				Kind:    LintUnusedPipeline,
				Path:    NodePath{"pipelines", name},
				Message: fmt.Sprintf("pipeline '%s' não é usado por nenhum watcher", name),
			})
		}
	}
	return out
}

func lintStepOrder(cfg *Config) []LintWarning {
	var out []LintWarning
	for _, name := range sortedPipelineNames(cfg) {
		steps := cfg.Pipelines[name].Steps
		for _, rule := range stepOrderRules {
			firstIdx, thenIdx := -1, -1
			for i, s := range steps {
				if s.Action == rule.first && firstIdx == -1 {
					firstIdx = i
				}
				if s.Action == rule.then && thenIdx == -1 {
					thenIdx = i
				}
			}
			if firstIdx > thenIdx && thenIdx != -1 {
				out = append(out, LintWarning{
					Kind: LintStepOrder,
					Path: NodePath{"pipelines", name, "steps", thenIdx},
					Message: fmt.Sprintf("pipeline '%s': %s (passo %d) vem antes de %s (passo %d); %s",
						name, rule.then, thenIdx+1, rule.first, firstIdx+1, rule.why),
				})
			}
		}
	}
	return out
}

// mirrorEnd é um passo mirror.sync e as pastas dos watchers que o disparam.
type mirrorEnd struct {
	pipeline string
	step     int
	target   string
	sources  map[string]bool
	params   map[string]interface{}
	// state é o caminho absoluto do manifesto (state_file resolvido).
	state string
}

func (e mirrorEnd) label() string { return fmt.Sprintf("%s (passo %d)", e.pipeline, e.step+1) }

func collectMirrorEnds(cfg *Config) []mirrorEnd {
	sources := map[string]map[string]bool{}
	for _, w := range cfg.Watchers {
		path := w.ResolvedPath
		if path == "" {
			path = ExpandPath(w.Path)
		}
		for _, p := range w.Pipelines {
			if sources[p] == nil {
				sources[p] = map[string]bool{}
			}
			sources[p][path] = true
		}
	}

	var ends []mirrorEnd
	for _, name := range sortedPipelineNames(cfg) {
		for i, s := range cfg.Pipelines[name].Steps {
			if s.Action != "mirror.sync" {
				continue
			}
			target, _ := s.Params["target"].(string)
			if target == "" || len(sources[name]) == 0 {
				continue
			}
			targetAbs := ExpandPath(target)
			ends = append(ends, mirrorEnd{
				pipeline: name, step: i, target: targetAbs,
				sources: sources[name], params: s.Params,
				state: resolveMirrorState(s.Params, targetAbs),
			})
		}
	}
	return ends
}

func lintMirrorPairs(cfg *Config) []LintWarning {
	ends := collectMirrorEnds(cfg)
	spec := LookupAction("mirror.sync")
	var out []LintWarning
	for i := 0; i < len(ends); i++ {
		for j := i + 1; j < len(ends); j++ {
			a, b := ends[i], ends[j]
			if !b.sources[a.target] || !a.sources[b.target] {
				continue
			}
			var diffs []string
			if filepath.Clean(a.state) != filepath.Clean(b.state) {
				diffs = append(diffs, fmt.Sprintf(
					"state_file (%s: %s, %s: %s; as duas pontas precisam do mesmo manifesto)",
					a.pipeline, a.state, b.pipeline, b.state))
			}
			manifestRels := manifestRelPaths(a, b)
			for _, key := range mirrorCompared {
				if d := diffMirrorParam(spec.Param(key), a, b, manifestRels); d != "" {
					diffs = append(diffs, d)
				}
			}
			if len(diffs) == 0 {
				continue
			}
			out = append(out, LintWarning{
				Kind:    LintMirrorPair,
				Path:    NodePath{"pipelines", a.pipeline, "steps", a.step},
				Related: []NodePath{{"pipelines", b.pipeline, "steps", b.step}},
				Message: fmt.Sprintf("par de espelho %s ↔ %s diverge: %s",
					a.label(), b.label(), strings.Join(diffs, "; ")),
			})
		}
	}
	return out
}

// MirrorPartner devolve o passo mirror.sync que forma par com o passo step do
// pipeline dado (a outra ponta do espelho), se houver.
func MirrorPartner(cfg *Config, pipeline string, step int) (NodePath, bool) {
	ends := collectMirrorEnds(cfg)
	for _, a := range ends {
		if a.pipeline != pipeline || a.step != step {
			continue
		}
		for _, b := range ends {
			if b.pipeline == a.pipeline && b.step == a.step {
				continue
			}
			if b.sources[a.target] && a.sources[b.target] {
				return NodePath{"pipelines", b.pipeline, "steps", b.step}, true
			}
		}
	}
	return nil, false
}

// diffMirrorParam descreve a diferença de um parâmetro entre as duas pontas,
// ou "" se forem iguais. Valores omitidos contam como o padrão da ação. No
// exclude, entradas que só cobrem o manifesto (manifestRels) não contam: o
// mirror.sync já exclui o manifesto sozinho.
func diffMirrorParam(f *Field, a, b mirrorEnd, manifestRels []string) string {
	if f.Kind == KindStringList {
		la, lb := stringSet(a.params[f.Key]), stringSet(b.params[f.Key])
		if f.Key == "exclude" {
			dropManifestEntries(la, manifestRels)
			dropManifestEntries(lb, manifestRels)
		}
		onlyA, onlyB := setMinus(la, lb), setMinus(lb, la)
		if len(onlyA) == 0 && len(onlyB) == 0 {
			return ""
		}
		var parts []string
		if len(onlyA) > 0 {
			parts = append(parts, fmt.Sprintf("só em %s: %s", a.pipeline, strings.Join(onlyA, ", ")))
		}
		if len(onlyB) > 0 {
			parts = append(parts, fmt.Sprintf("só em %s: %s", b.pipeline, strings.Join(onlyB, ", ")))
		}
		return fmt.Sprintf("%s (%s)", f.Key, strings.Join(parts, "; "))
	}

	va, vb := scalarOrDefault(a.params[f.Key], f), scalarOrDefault(b.params[f.Key], f)
	if va == vb {
		return ""
	}
	return fmt.Sprintf("%s (%s: %s, %s: %s)", f.Key, a.pipeline, va, b.pipeline, vb)
}

func scalarOrDefault(v interface{}, f *Field) string {
	if v == nil {
		return f.Default
	}
	return fmt.Sprint(v)
}

func stringSet(v interface{}) map[string]bool {
	set := map[string]bool{}
	switch list := v.(type) {
	case []interface{}:
		for _, it := range list {
			set[fmt.Sprint(it)] = true
		}
	case []string:
		for _, it := range list {
			set[it] = true
		}
	}
	return set
}

func setMinus(a, b map[string]bool) []string {
	var out []string
	for k := range a {
		if !b[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// resolveMirrorState devolve o caminho absoluto do manifesto de um passo
// mirror.sync, como o próprio passo o resolve: relativo ao destino, ou absoluto.
func resolveMirrorState(params map[string]interface{}, target string) string {
	state, _ := params["state_file"].(string)
	state = strings.TrimSpace(state)
	if state == "" {
		if f := LookupAction("mirror.sync").Param("state_file"); f != nil {
			state = f.Default
		}
	}
	state = ExpandPath(state)
	if !filepath.IsAbs(state) {
		state = filepath.Join(target, state)
	}
	return filepath.Clean(state)
}

// manifestRelPaths devolve os caminhos dos manifestos das duas pontas,
// relativos às pastas do par (origens e destinos), que é como aparecem num
// exclude.
func manifestRelPaths(ends ...mirrorEnd) []string {
	roots := map[string]bool{}
	states := map[string]bool{}
	for _, e := range ends {
		roots[e.target] = true
		for src := range e.sources {
			roots[src] = true
		}
		states[e.state] = true
	}
	var out []string
	for state := range states {
		for root := range roots {
			rel, err := filepath.Rel(root, state)
			if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
				continue
			}
			out = append(out, filepath.ToSlash(rel))
		}
	}
	sort.Strings(out)
	return out
}

// dropManifestEntries tira do conjunto as entradas de exclude que casam com o
// caminho de algum manifesto.
func dropManifestEntries(set map[string]bool, manifestRels []string) {
	for entry := range set {
		norm := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(entry)), "./")
		g, err := glob.Compile(norm, '/')
		if err != nil {
			continue
		}
		for _, rel := range manifestRels {
			if norm == rel || g.Match(rel) {
				delete(set, entry)
				break
			}
		}
	}
}

// lintMirrorStateTracked avisa quando o manifesto de um mirror.sync está
// rastreado pelo git: ele é estado local da máquina, e versionado pesa no
// histórico e gera conflito entre máquinas. Para arquivo não rastreado, o
// próprio mirror.sync o põe em .git/info/exclude.
func lintMirrorStateTracked(cfg *Config) []LintWarning {
	seen := map[string]bool{}
	var out []LintWarning
	for _, e := range collectMirrorEnds(cfg) {
		if seen[e.state] {
			continue
		}
		seen[e.state] = true
		root, rel, ok := gitRepoContaining(e.state)
		if !ok || !gitIndexTracks(root, rel) {
			continue
		}
		out = append(out, LintWarning{
			Kind: LintMirrorStateTracked,
			Path: NodePath{"pipelines", e.pipeline, "steps", e.step},
			Message: fmt.Sprintf("%s: o manifesto %s está versionado no git de %s; mova o state_file para fora do "+
				"repositório (ex.: ~/.local/state/watchflow/) em cada máquina e só depois rode 'git rm --cached %s'",
				e.label(), e.state, root, rel),
		})
	}
	return out
}
