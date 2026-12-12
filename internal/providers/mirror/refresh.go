package mirror

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/watchflow/watchflow/internal/locking"
	"github.com/watchflow/watchflow/internal/normalizer"
	"github.com/watchflow/watchflow/internal/providers"
)

// refreshMu serializa refreshManifest entre as duas pontas de um par. Contra um
// espelhamento completo não é preciso mais nada: ele detém a trava das duas
// pastas, e refreshManifest só roda com a trava de uma delas.
var refreshMu sync.Mutex

// refreshManifest registra no manifesto os arquivos trazidos pelo pull que já
// estão iguais nas duas pastas (inclusive os ausentes em ambas). Não copia nem
// remove nada.
//
// Quando outra máquina espelha e publica os dois repositórios do par, aqui eles
// são atualizados só por pull, cada um no seu tempo, e only_on_local_changes
// pula o espelho. Sem este registro a base ficava parada na última edição
// local: bastava um dos lados receber uma versão nova antes do outro para os
// dois divergirem da base, e o espelho acusava um conflito inexistente.
//
// O primeiro pull ainda encontra os lados diferentes e não registra nada; o
// segundo os encontra iguais. A comparação custa dois hashes por arquivo
// trazido, e não uma varredura das pastas.
func refreshManifest(runCtx context.Context, ctx *providers.StepContext, params *parsedParams) (int, error) {
	if len(ctx.PulledPaths) == 0 {
		return 0, nil
	}

	basePath := filepath.Clean(expandHome(ctx.BasePath))
	targetPath := filepath.Clean(expandHome(params.target))

	if !ctx.RepoLockHeld {
		unlock, err := locking.DefaultRepoLocker.LockContext(runCtx, basePath)
		if err != nil {
			return 0, err
		}
		defer unlock()
	}
	refreshMu.Lock()
	defer refreshMu.Unlock()

	statePath, stateRels := resolveStatePath(basePath, targetPath, params.stateFile)
	// Sem manifesto, quem o monta é a primeira sincronização completa.
	if _, err := os.Stat(statePath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	matcher, err := NewMatcher(params.include, params.exclude, stateRels...)
	if err != nil {
		return 0, err
	}
	manifest, err := LoadManifest(statePath)
	if err != nil {
		return 0, err
	}

	updated := 0
	for _, rel := range ctx.PulledPaths {
		if err := runCtx.Err(); err != nil {
			return 0, err
		}
		if !matcher.MatchFile(rel) {
			continue
		}
		hashBase, err := hashIfRegular(filepath.Join(basePath, filepath.FromSlash(rel)))
		if err != nil {
			return 0, err
		}
		hashTarget, err := hashIfRegular(filepath.Join(targetPath, filepath.FromSlash(rel)))
		if err != nil {
			return 0, err
		}
		if hashBase != hashTarget || manifest.Files[rel] == hashBase {
			continue
		}
		if hashBase == "" {
			delete(manifest.Files, rel)
		} else {
			manifest.Files[rel] = hashBase
		}
		updated++
	}
	if updated == 0 {
		return 0, nil
	}

	if params.suppressEcho {
		normalizer.DefaultEchoSuppressor.Suppress(statePath, preOpSuppressWindow)
	}
	if err := SaveManifest(statePath, manifest); err != nil {
		return 0, err
	}
	if params.suppressEcho {
		normalizer.DefaultEchoSuppressor.SuppressContent(statePath, echoTailWindow)
	}
	return updated, nil
}

// hashIfRegular devolve o hash do arquivo, ou "" se ele não existir ou não for
// um arquivo regular (o mesmo critério da varredura do espelho).
func hashIfRegular(path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", nil
	}
	hash, err := hashFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil // removido entre o Lstat e a leitura
	}
	return hash, err
}
