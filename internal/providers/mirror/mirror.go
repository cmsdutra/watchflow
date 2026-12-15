package mirror

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/watchflow/watchflow/internal/locking"
	"github.com/watchflow/watchflow/internal/logger"
	"github.com/watchflow/watchflow/internal/normalizer"
	"github.com/watchflow/watchflow/internal/providers"
)

const (
	targetLockTimeout   = 3 * time.Second
	preOpSuppressWindow = 5 * time.Second
	echoTailWindow      = 2 * time.Second
)

func init() {
	_ = providers.Register(&SyncAction{})
}

// Register registra todas as ações do provedor Mirror no catálogo especificado.
func Register(reg *providers.Registry) error {
	return reg.Register(&SyncAction{})
}

// SyncAction implementa a action 'mirror.sync', realizando espelhamento
// seletivo bidirecional (ou unidirecional) de 3 vias entre BasePath e target.
type SyncAction struct{}

// Name retorna o identificador canônico da action.
func (a *SyncAction) Name() string {
	return "mirror.sync"
}

type parsedParams struct {
	target             string
	include            []string
	exclude            []string
	direction          Direction
	stateFile          string
	allowDelete        bool
	pruneEmptyDirs     bool
	suppressEcho       bool
	onlyOnLocalChanges bool
	// resolver é o comando do resolvedor externo de conflitos (vazio = desligado).
	resolver        []string
	resolverTimeout time.Duration
}

var syncParams = []string{
	"target", "include", "exclude", "direction",
	"state_file", "delete", "prune_empty_dirs", "suppress_echo",
	"only_on_local_changes", "conflict_resolver", "conflict_resolver_timeout",
}

// ParamNames devolve os parâmetros aceitos pela action.
func (a *SyncAction) ParamNames() []string { return syncParams }

// Validate valida os parâmetros da action 'mirror.sync' antes da execução.
func (a *SyncAction) Validate(params map[string]interface{}) error {
	_, err := parseParams(params)
	return err
}

func parseParams(params map[string]interface{}) (*parsedParams, error) {
	if err := rejectUnknownParams(params, syncParams...); err != nil {
		return nil, err
	}

	out := &parsedParams{
		direction:      DirectionBidirectional,
		stateFile:      DefaultStateFile,
		allowDelete:    true,
		pruneEmptyDirs: true,
		suppressEcho:   false,
	}

	if params == nil {
		return nil, fmt.Errorf("parâmetro obrigatório 'target' não fornecido")
	}

	rawTarget, ok := params["target"]
	if !ok {
		return nil, fmt.Errorf("parâmetro obrigatório 'target' não fornecido")
	}
	targetStr, ok := rawTarget.(string)
	if !ok || strings.TrimSpace(targetStr) == "" {
		return nil, fmt.Errorf("parâmetro 'target' deve ser uma string não vazia")
	}
	out.target = strings.TrimSpace(targetStr)

	if rawInc, ok := params["include"]; ok {
		list, err := toStringSlice(rawInc, "include")
		if err != nil {
			return nil, err
		}
		out.include = list
	}

	if rawExc, ok := params["exclude"]; ok {
		list, err := toStringSlice(rawExc, "exclude")
		if err != nil {
			return nil, err
		}
		out.exclude = list
	}

	if rawDir, ok := params["direction"]; ok {
		dirStr, ok := rawDir.(string)
		if !ok {
			return nil, fmt.Errorf("parâmetro 'direction' deve ser uma string")
		}
		switch Direction(strings.TrimSpace(dirStr)) {
		case DirectionBidirectional, DirectionPush, DirectionPull:
			out.direction = Direction(strings.TrimSpace(dirStr))
		default:
			return nil, fmt.Errorf("parâmetro 'direction' inválido '%s'; use: bidirectional, push, pull", dirStr)
		}
	}

	if rawState, ok := params["state_file"]; ok {
		stateStr, ok := rawState.(string)
		if !ok || strings.TrimSpace(stateStr) == "" {
			return nil, fmt.Errorf("parâmetro 'state_file' deve ser uma string não vazia")
		}
		out.stateFile = strings.TrimSpace(stateStr)
	}

	if rawDel, ok := params["delete"]; ok {
		b, ok := rawDel.(bool)
		if !ok {
			return nil, fmt.Errorf("parâmetro 'delete' deve ser um booleano")
		}
		out.allowDelete = b
	}

	if rawPrune, ok := params["prune_empty_dirs"]; ok {
		b, ok := rawPrune.(bool)
		if !ok {
			return nil, fmt.Errorf("parâmetro 'prune_empty_dirs' deve ser um booleano")
		}
		out.pruneEmptyDirs = b
	}

	if rawEcho, ok := params["suppress_echo"]; ok {
		b, ok := rawEcho.(bool)
		if !ok {
			return nil, fmt.Errorf("parâmetro 'suppress_echo' deve ser um booleano")
		}
		out.suppressEcho = b
	}

	if rawLocal, ok := params["only_on_local_changes"]; ok {
		b, ok := rawLocal.(bool)
		if !ok {
			return nil, fmt.Errorf("parâmetro 'only_on_local_changes' deve ser um booleano")
		}
		out.onlyOnLocalChanges = b
	}

	if rawRes, ok := params["conflict_resolver"]; ok {
		list, err := toStringSlice(rawRes, "conflict_resolver")
		if err != nil {
			return nil, err
		}
		if len(list) > 0 && strings.TrimSpace(list[0]) == "" {
			return nil, fmt.Errorf("parâmetro 'conflict_resolver': o primeiro item (programa) não pode ser vazio")
		}
		out.resolver = list
	}

	if rawTimeout, ok := params["conflict_resolver_timeout"]; ok {
		s, ok := rawTimeout.(string)
		if !ok {
			return nil, fmt.Errorf("parâmetro 'conflict_resolver_timeout' deve ser uma duração (ex.: 60s)")
		}
		d, err := time.ParseDuration(strings.TrimSpace(s))
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("parâmetro 'conflict_resolver_timeout' inválido '%s' (ex.: 60s)", s)
		}
		out.resolverTimeout = d
	}

	// Compila os globs na validação para rejeitar erros de sintaxe já no 'config validate'.
	stateRel := ""
	if !filepath.IsAbs(expandHome(out.stateFile)) {
		stateRel = out.stateFile
	}
	if _, err := NewMatcher(out.include, out.exclude, stateRel); err != nil {
		return nil, err
	}

	return out, nil
}

// Execute executa o espelhamento seletivo entre BasePath (A) e target (B).
func (a *SyncAction) Execute(ctx *providers.StepContext) (*providers.StepResult, error) {
	if ctx == nil || ctx.BasePath == "" {
		return nil, fmt.Errorf("caminho base do watcher não fornecido")
	}

	runCtx := ctx.Context
	if runCtx == nil {
		runCtx = context.Background()
	}

	params, err := parseParams(ctx.StepParams)
	if err != nil {
		return &providers.StepResult{
			Success:      false,
			ErrorMessage: err.Error(),
		}, err
	}

	if params.onlyOnLocalChanges && len(ctx.ChangedFiles) == 0 {
		output := "only_on_local_changes ativo sem alterações locais; espelhamento pulado"
		updated, err := refreshManifest(runCtx, ctx, params)
		switch {
		case err != nil:
			// Não derruba o pipeline: o pull já foi concluído, e o pior caso é
			// uma base velha, que para em conflito sem sobrescrever nada.
			logger.For("mirror").Warn("falha ao atualizar o manifesto após o pull",
				slog.String("origem", ctx.BasePath), slog.Any("error", err))
		case updated > 0:
			output += fmt.Sprintf("; manifesto atualizado com %d arquivo(s) já iguais nas duas pastas", updated)
		}
		return &providers.StepResult{
			Success: true,
			Skipped: true,
			Output:  output,
		}, nil
	}

	basePath := filepath.Clean(expandHome(ctx.BasePath))
	targetPath := filepath.Clean(expandHome(params.target))

	if err := os.MkdirAll(targetPath, 0o755); err != nil {
		return &providers.StepResult{
			Success:      false,
			ErrorMessage: fmt.Sprintf("falha ao preparar diretório destino '%s': %v", targetPath, err),
		}, err
	}

	canonBase := canonicalDir(basePath)
	canonTarget := canonicalDir(targetPath)
	if canonBase == canonTarget {
		err := fmt.Errorf("origem e destino do espelhamento apontam para o mesmo diretório '%s'", canonBase)
		return &providers.StepResult{
			Success:      false,
			ErrorMessage: err.Error(),
		}, err
	}

	// Adquire trava sobre os diretórios envolvidos sem risco de deadlock AB-BA.
	unlock, transient, lockErr := acquireMirrorLocks(runCtx, basePath, targetPath, ctx.RepoLockHeld)
	if lockErr != nil {
		return &providers.StepResult{
			Success:      false,
			TransientErr: transient,
			ErrorMessage: fmt.Sprintf("falha ao adquirir trava do diretório destino '%s': %v", targetPath, lockErr),
		}, lockErr
	}
	defer unlock()

	statePath, stateRels := resolveStatePath(basePath, targetPath, params.stateFile)
	matcher, err := NewMatcher(params.include, params.exclude, stateRels...)
	if err != nil {
		return &providers.StepResult{
			Success:      false,
			ErrorMessage: err.Error(),
		}, err
	}

	manifest, err := LoadManifest(statePath)
	if err != nil {
		return &providers.StepResult{
			Success:      false,
			ErrorMessage: err.Error(),
		}, err
	}

	filesA, err := scanDirectory(runCtx, basePath, matcher)
	if err != nil {
		return &providers.StepResult{
			Success:      false,
			ErrorMessage: fmt.Sprintf("falha ao varrer origem '%s': %v", basePath, err),
		}, err
	}

	filesB, err := scanDirectory(runCtx, targetPath, matcher)
	if err != nil {
		return &providers.StepResult{
			Success:      false,
			ErrorMessage: fmt.Sprintf("falha ao varrer destino '%s': %v", targetPath, err),
		}, err
	}

	plan := Plan(manifest.Files, filesA, filesB, PlanOptions{
		Direction: params.direction,
		Delete:    params.allowDelete,
	})

	if resolved := resolveByHistory(runCtx, plan, basePath, targetPath, filesA, filesB); len(resolved) > 0 {
		logger.For("mirror").Info("divergência resolvida pelo histórico do Git: só um dos lados avançou",
			slog.String("origem", basePath),
			slog.String("destino", targetPath),
			slog.Any("arquivos", resolved))
	}

	// Conflitos restantes vão ao resolvedor externo, se houver um configurado.
	// Ele resolve todos ou nenhum (ver resolver.go).
	var resolution *resolverOutcome
	var resolverFailure string
	if len(plan.Conflicts) > 0 && len(params.resolver) > 0 {
		out, transient, resErr := runConflictResolver(runCtx, params, ctx.WatcherName, statePath, basePath, targetPath,
			plan.Conflicts, manifest.Files, filesA, filesB, matcher)
		switch {
		case resErr == nil:
			resolution = out
			plan.Conflicts = nil
		case transient:
			return &providers.StepResult{
				Success:      false,
				TransientErr: true,
				ErrorMessage: resErr.Error(),
			}, resErr
		default:
			resolverFailure = resErr.Error()
			logger.For("mirror").Warn("resolvedor de conflitos não resolveu; o espelho para em conflito",
				slog.String("origem", basePath),
				slog.String("destino", targetPath),
				slog.String("erro", resolverFailure))
		}
	}

	// Regra anti-data-loss: havendo qualquer conflito, aborta antes de tocar no disco.
	if len(plan.Conflicts) > 0 {
		msg := formatConflicts(plan.Conflicts)
		if resolverFailure != "" {
			msg += " [" + resolverFailure + "]"
		}
		return &providers.StepResult{
			Success:      false,
			ConflictErr:  true,
			ErrorMessage: msg,
			Output:       msg,
		}, fmt.Errorf("%w: %s", providers.ErrConflict, msg)
	}

	_, stateStatErr := os.Stat(statePath)
	stateExists := stateStatErr == nil
	stateUnchanged := stateExists && mapsEqual(manifest.Files, plan.NextState)

	if resolution != nil {
		// Confere os lados antes de qualquer gravação do plano: se algo mudou
		// enquanto o resolvedor decidia, nada é gravado e o job é refeito.
		if err := verifyResolverTargets(resolution, basePath, targetPath); err != nil {
			return &providers.StepResult{Success: false, TransientErr: true, ErrorMessage: err.Error()}, err
		}
	}

	if !plan.HasChanges() && stateUnchanged && resolution == nil {
		return &providers.StepResult{
			Success: true,
			Skipped: true,
			Output:  "nenhuma alteração a espelhar",
		}, nil
	}

	affected := make([]string, 0, len(plan.CopyAtoB)+len(plan.CopyBtoA)+len(plan.DeleteA)+len(plan.DeleteB))
	// Arquivos que mudaram entre a varredura e a cópia (ex.: salvos no meio de
	// uma digitação). O manifesto recebe o hash do que foi copiado.
	var changedDuringCopy []string

	for _, rel := range plan.CopyAtoB {
		if err := runCtx.Err(); err != nil {
			return &providers.StepResult{Success: false, ErrorMessage: err.Error()}, err
		}
		src := filepath.Join(basePath, filepath.FromSlash(rel))
		dst := filepath.Join(targetPath, filepath.FromSlash(rel))
		copied, err := applyCopy(src, dst, params.suppressEcho)
		if err != nil {
			return &providers.StepResult{
				Success:      false,
				ErrorMessage: fmt.Sprintf("falha ao copiar '%s' para destino: %v", rel, err),
			}, err
		}
		recordCopiedHash(plan.NextState, rel, copied, &changedDuringCopy)
		affected = append(affected, rel)
	}

	for _, rel := range plan.CopyBtoA {
		if err := runCtx.Err(); err != nil {
			return &providers.StepResult{Success: false, ErrorMessage: err.Error()}, err
		}
		src := filepath.Join(targetPath, filepath.FromSlash(rel))
		dst := filepath.Join(basePath, filepath.FromSlash(rel))
		copied, err := applyCopy(src, dst, params.suppressEcho)
		if err != nil {
			return &providers.StepResult{
				Success:      false,
				ErrorMessage: fmt.Sprintf("falha ao copiar '%s' para origem: %v", rel, err),
			}, err
		}
		recordCopiedHash(plan.NextState, rel, copied, &changedDuringCopy)
		affected = append(affected, rel)
	}

	for _, rel := range plan.DeleteB {
		if err := runCtx.Err(); err != nil {
			return &providers.StepResult{Success: false, ErrorMessage: err.Error()}, err
		}
		dst := filepath.Join(targetPath, filepath.FromSlash(rel))
		if err := applyDelete(dst, targetPath, params.pruneEmptyDirs, params.suppressEcho); err != nil {
			return &providers.StepResult{
				Success:      false,
				ErrorMessage: fmt.Sprintf("falha ao remover '%s' do destino: %v", rel, err),
			}, err
		}
		affected = append(affected, rel)
	}

	for _, rel := range plan.DeleteA {
		if err := runCtx.Err(); err != nil {
			return &providers.StepResult{Success: false, ErrorMessage: err.Error()}, err
		}
		dst := filepath.Join(basePath, filepath.FromSlash(rel))
		if err := applyDelete(dst, basePath, params.pruneEmptyDirs, params.suppressEcho); err != nil {
			return &providers.StepResult{
				Success:      false,
				ErrorMessage: fmt.Sprintf("falha ao remover '%s' da origem: %v", rel, err),
			}, err
		}
		affected = append(affected, rel)
	}

	if resolution != nil {
		written, err := applyResolverWrites(resolution, basePath, targetPath, params, plan.NextState)
		affected = append(affected, written...)
		if err != nil {
			return &providers.StepResult{Success: false, ErrorMessage: err.Error()}, err
		}
		logger.For("mirror").Info("conflitos resolvidos pelo resolvedor externo",
			slog.String("origem", basePath),
			slog.String("destino", targetPath),
			slog.String("pedido", resolution.workdir),
			slog.Any("decisoes", resolution.summary))
	}

	if len(changedDuringCopy) > 0 {
		logger.For("mirror").Info("arquivos alterados durante o espelhamento; manifesto registra o conteúdo copiado",
			slog.String("origem", basePath),
			slog.String("destino", targetPath),
			slog.Any("arquivos", changedDuringCopy))
	}

	if !stateUnchanged || !mapsEqual(manifest.Files, plan.NextState) {
		if params.suppressEcho {
			normalizer.DefaultEchoSuppressor.Suppress(statePath, preOpSuppressWindow)
		}
		nextManifest := &Manifest{
			Version: currentManifestVersion,
			Files:   plan.NextState,
		}
		if err := SaveManifest(statePath, nextManifest); err != nil {
			return &providers.StepResult{
				Success:      false,
				ErrorMessage: fmt.Sprintf("falha ao salvar manifesto '%s': %v", statePath, err),
			}, err
		}
		if params.suppressEcho {
			normalizer.DefaultEchoSuppressor.SuppressContent(statePath, echoTailWindow)
		}
		keepManifestOutOfGit(statePath)
	}

	output := fmt.Sprintf("espelhamento concluído (A→B: %d, B→A: %d, del A: %d, del B: %d)",
		len(plan.CopyAtoB), len(plan.CopyBtoA), len(plan.DeleteA), len(plan.DeleteB))
	if resolution != nil {
		output += fmt.Sprintf("; resolvedor: %d conflito(s) resolvido(s), pedido em %s",
			len(resolution.summary), resolution.workdir)
	}

	return &providers.StepResult{
		Success:       true,
		AffectedPaths: affected,
		Output:        output,
	}, nil
}

// testHookBeforeCopy, quando definido (só em testes), roda antes de cada cópia
// com o caminho de origem: permite alterar o arquivo entre a varredura e a cópia.
var testHookBeforeCopy func(src string)

// applyCopy copia src para dst e devolve o sha256 do conteúdo gravado.
func applyCopy(src, dst string, suppressEcho bool) (string, error) {
	if testHookBeforeCopy != nil {
		testHookBeforeCopy(src)
	}
	if suppressEcho {
		normalizer.DefaultEchoSuppressor.Suppress(dst, preOpSuppressWindow)
	}
	copied, err := copyFileAtomic(src, dst)
	if err != nil {
		return "", err
	}
	if suppressEcho {
		normalizer.DefaultEchoSuppressor.SuppressContent(dst, echoTailWindow)
	}
	return copied, nil
}

// recordCopiedHash grava no próximo estado o hash do que foi de fato copiado.
// Se a origem mudou depois da varredura, o manifesto passa a descrever o
// destino; a mudança seguinte da origem aparece como alteração de um lado só,
// e não como conflito.
func recordCopiedHash(next map[string]string, rel, copied string, changed *[]string) {
	if next[rel] != copied {
		*changed = append(*changed, rel)
	}
	next[rel] = copied
}

func applyDelete(dst, root string, pruneEmpty, suppressEcho bool) error {
	if suppressEcho {
		normalizer.DefaultEchoSuppressor.Suppress(dst, preOpSuppressWindow)
	}
	if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
		return err
	}
	if suppressEcho {
		normalizer.DefaultEchoSuppressor.Suppress(dst, echoTailWindow)
	}
	if pruneEmpty {
		pruneEmptyParents(filepath.Dir(dst), root)
	}
	return nil
}

// pruneEmptyParents remove diretórios ancestrais vazios até (sem incluir) root.
func pruneEmptyParents(dir, root string) {
	cleanRoot := filepath.Clean(root)
	cur := filepath.Clean(dir)
	for cur != cleanRoot && cur != "." && cur != string(filepath.Separator) {
		if !strings.HasPrefix(cur, cleanRoot+string(filepath.Separator)) {
			break
		}
		entries, err := os.ReadDir(cur)
		if err != nil || len(entries) > 0 {
			break
		}
		if err := os.Remove(cur); err != nil {
			break
		}
		cur = filepath.Dir(cur)
	}
}

// scanDirectory percorre root e retorna o mapa relPath(slash) -> sha256 apenas
// para arquivos regulares que casam com matcher. Diretórios excluídos são podados.
func scanDirectory(ctx context.Context, root string, matcher *Matcher) (map[string]string, error) {
	files := make(map[string]string)

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == root {
			return nil
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)

		if d.IsDir() {
			if matcher.ShouldSkipDir(relSlash) {
				return filepath.SkipDir
			}
			return nil
		}

		// Ignora symlinks e arquivos especiais para não escapar da raiz nem travar em pipes.
		if !d.Type().IsRegular() {
			return nil
		}

		if !matcher.MatchFile(relSlash) {
			return nil
		}

		h, err := hashFile(path)
		if err != nil {
			return fmt.Errorf("falha ao calcular hash de '%s': %w", relSlash, err)
		}
		files[relSlash] = h
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// acquireMirrorLocks trava BasePath e targetPath sem risco de deadlock AB-BA.
func acquireMirrorLocks(ctx context.Context, basePath, targetPath string, baseAlreadyHeld bool) (func(), bool, error) {
	if baseAlreadyHeld {
		lockCtx, cancel := context.WithTimeout(ctx, targetLockTimeout)
		defer cancel()
		unlockTarget, err := locking.DefaultRepoLocker.LockContext(lockCtx, targetPath)
		if err != nil {
			// Se o contexto pai não foi cancelado, o destino está ocupado por outro pipeline: erro transitório.
			transient := ctx.Err() == nil
			return nil, transient, err
		}
		return unlockTarget, false, nil
	}

	// Sem trava prévia: ordena lexicograficamente para evitar deadlock entre dois chamadores.
	first, second := basePath, targetPath
	if canonicalDir(second) < canonicalDir(first) {
		first, second = second, first
	}

	unlockFirst, err := locking.DefaultRepoLocker.LockContext(ctx, first)
	if err != nil {
		return nil, ctx.Err() == nil, err
	}

	lockCtx, cancel := context.WithTimeout(ctx, targetLockTimeout)
	defer cancel()
	unlockSecond, err := locking.DefaultRepoLocker.LockContext(lockCtx, second)
	if err != nil {
		unlockFirst()
		return nil, ctx.Err() == nil, err
	}

	return func() {
		unlockSecond()
		unlockFirst()
	}, false, nil
}

// resolveStatePath devolve o caminho absoluto do manifesto e os caminhos
// relativos que o Matcher deve excluir: o manifesto nunca é espelhado, esteja
// ele dentro do destino (caso padrão, state_file relativo) ou da origem
// (state_file absoluto compartilhado pelas duas pontas de um par).
func resolveStatePath(basePath, targetPath, stateFile string) (absPath string, relsForMatcher []string) {
	expanded := expandHome(stateFile)
	if !filepath.IsAbs(expanded) {
		cleanRel := filepath.Clean(expanded)
		return filepath.Join(targetPath, cleanRel), []string{filepath.ToSlash(cleanRel)}
	}
	cleanAbs := filepath.Clean(expanded)
	for _, root := range []string{targetPath, basePath} {
		if rel, ok := relInside(root, cleanAbs); ok {
			relsForMatcher = append(relsForMatcher, rel)
		}
	}
	return cleanAbs, relsForMatcher
}

// relInside devolve path relativo a root (com '/') se path estiver dentro de root.
func relInside(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if path == "~" {
				return home
			}
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func canonicalDir(path string) string {
	clean := filepath.Clean(path)
	if realPath, err := filepath.EvalSymlinks(clean); err == nil {
		return realPath
	}
	return clean
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || va != vb {
			return false
		}
	}
	return true
}

func toStringSlice(raw interface{}, field string) ([]string, error) {
	switch v := raw.(type) {
	case []string:
		return v, nil
	case []interface{}:
		out := make([]string, 0, len(v))
		for i, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("parâmetro '%s[%d]' deve ser uma string", field, i)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("parâmetro '%s' deve ser uma lista de strings", field)
	}
}

func rejectUnknownParams(params map[string]interface{}, allowed ...string) error {
	if len(params) == 0 {
		return nil
	}
	valid := make(map[string]bool, len(allowed))
	for _, k := range allowed {
		valid[k] = true
	}
	var unknown []string
	for k := range params {
		if !valid[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return fmt.Errorf("parâmetro(s) desconhecido(s) em mirror.sync: %s (aceitos: %s)",
			strings.Join(unknown, ", "), strings.Join(allowed, ", "))
	}
	return nil
}
