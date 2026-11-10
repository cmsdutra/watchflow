package watcher

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/fsnotify/fsnotify"
)

// DirectoryTree gerencia o conjunto de diretórios vigiados recursivamente em memória.
//
// Duas travas, com papéis distintos:
//   - opMu serializa as MUTAÇÕES (Add/Remove no fsnotify + mapa), de modo que
//     AddDir, RemoveDir e Suspend nunca se intercalem e deixem um watch órfão
//     ou um ponto cego. Pode ser segurada durante chamadas ao fsnotify porque
//     o leitor dos eventos do fsnotify (Watcher.pump) jamais a toma.
//   - mu protege só o mapa, para leituras rápidas (Has, List, Count), e NUNCA
//     é segurada durante uma chamada ao fsnotify.
type DirectoryTree struct {
	opMu      sync.Mutex
	mu        sync.RWMutex
	dirs      map[string]bool
	suspended bool
	fsWatcher *fsnotify.Watcher
	// root nunca é pulado; skip decide quais subpastas não vigiar.
	root string
	skip func(absPath string) bool
}

// NewDirectoryTree instancia um novo gerenciador de árvore de diretórios.
func NewDirectoryTree(fsWatcher *fsnotify.Watcher) *DirectoryTree {
	return &DirectoryTree{
		dirs:      make(map[string]bool),
		fsWatcher: fsWatcher,
	}
}

// skipped informa se o diretório deve ficar fora do monitoramento.
func (dt *DirectoryTree) skipped(path string) bool {
	if dt.skip == nil {
		return false
	}
	cleanPath := filepath.Clean(path)
	if cleanPath == dt.root {
		return false
	}
	return dt.skip(cleanPath)
}

// AddDir adiciona um único diretório ao monitor fsnotify e ao mapa interno.
func (dt *DirectoryTree) AddDir(path string) error {
	cleanPath := filepath.Clean(path)

	dt.opMu.Lock()
	defer dt.opMu.Unlock()

	dt.mu.RLock()
	// Um evento em voo não pode reabrir um handle que Suspend acabou de devolver.
	skip := dt.suspended || dt.dirs[cleanPath]
	dt.mu.RUnlock()
	if skip {
		return nil
	}

	if err := dt.fsWatcher.Add(cleanPath); err != nil {
		return fmt.Errorf("falha ao adicionar diretório '%s' ao fsnotify: %w", cleanPath, err)
	}

	dt.mu.Lock()
	dt.dirs[cleanPath] = true
	dt.mu.Unlock()
	return nil
}

// RemoveDir remove o diretório do monitor fsnotify e do mapa interno.
func (dt *DirectoryTree) RemoveDir(path string) error {
	cleanPath := filepath.Clean(path)

	dt.opMu.Lock()
	defer dt.opMu.Unlock()

	dt.mu.Lock()
	watched := dt.dirs[cleanPath]
	delete(dt.dirs, cleanPath)
	dt.mu.Unlock()
	if !watched {
		return nil
	}

	// O inotify do Linux frequentemente remove descritores de diretórios deletados automaticamente;
	// ignoramos erro caso o watcher já tenha sido descartado pelo kernel.
	_ = dt.fsWatcher.Remove(cleanPath)
	return nil
}

// Suspend devolve ao sistema todos os handles de monitoramento e esvazia o mapa
// interno, deixando a árvore inerte até Resume. Novas adições viram no-op
// enquanto suspensa.
func (dt *DirectoryTree) Suspend() {
	dt.opMu.Lock()
	defer dt.opMu.Unlock()

	dt.mu.Lock()
	dt.suspended = true
	dirs := make([]string, 0, len(dt.dirs))
	for dir := range dt.dirs {
		dirs = append(dirs, dir)
	}
	dt.dirs = make(map[string]bool)
	dt.mu.Unlock()

	for _, dir := range dirs {
		_ = dt.fsWatcher.Remove(dir)
	}
}

// Resume reabilita o registro de diretórios. A árvore volta vazia: cabe ao
// chamador refazer a varredura, já que a hierarquia pode ter mudado durante a
// suspensão.
func (dt *DirectoryTree) Resume() {
	dt.opMu.Lock()
	defer dt.opMu.Unlock()
	dt.mu.Lock()
	defer dt.mu.Unlock()
	dt.suspended = false
}

// WalkAndAdd percorre recursivamente a partir de root e adiciona todas as
// subpastas encontradas, exceto as que skip manda pular (e tudo abaixo delas).
func (dt *DirectoryTree) WalkAndAdd(root string) error {
	cleanRoot := filepath.Clean(root)

	return filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// Se o diretório foi deletado durante a varredura, ignora
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}

		if !d.IsDir() {
			return nil
		}
		if dt.skipped(path) {
			return fs.SkipDir
		}
		if addErr := dt.AddDir(path); addErr != nil {
			// Se a pasta deixou de existir entre a leitura e o watch, ignora
			if os.IsNotExist(addErr) {
				return nil
			}
			return addErr
		}
		return nil
	})
}

// Has verifica se um diretório específico já está sendo vigiado.
func (dt *DirectoryTree) Has(path string) bool {
	dt.mu.RLock()
	defer dt.mu.RUnlock()
	return dt.dirs[filepath.Clean(path)]
}

// List retorna uma lista ordenada de todos os diretórios monitorados.
func (dt *DirectoryTree) List() []string {
	dt.mu.RLock()
	defer dt.mu.RUnlock()

	result := make([]string, 0, len(dt.dirs))
	for dir := range dt.dirs {
		result = append(result, dir)
	}
	sort.Strings(result)
	return result
}

// Count retorna o número total de diretórios vigiados.
func (dt *DirectoryTree) Count() int {
	dt.mu.RLock()
	defer dt.mu.RUnlock()
	return len(dt.dirs)
}
