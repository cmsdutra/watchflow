package mirror

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/watchflow/watchflow/internal/logger"
	"github.com/watchflow/watchflow/internal/proc"
)

// O manifesto é estado local da máquina: registra os hashes das duas pastas
// naquela máquina. Versionado, ele pesa no histórico (cada execução do espelho
// gera uma versão nova) e, com duas máquinas espelhando o mesmo par, os dois
// lados alteram o mesmo JSON e o git.safe_sync para em conflito. Por isso, ao
// gravá-lo dentro de um repositório Git, o mirror.sync o põe em
// .git/info/exclude, que é local e não altera o .gitignore do usuário.

// gitExcludeChecked guarda os manifestos já tratados neste processo, para não
// reler o info/exclude nem repetir o aviso a cada execução do espelho.
var gitExcludeChecked sync.Map

// keepManifestOutOfGit garante que o manifesto em statePath não entre nos
// commits do repositório que o contém. Falhas não interrompem o espelho: são
// registradas no log.
func keepManifestOutOfGit(statePath string) {
	if _, done := gitExcludeChecked.LoadOrStore(statePath, true); done {
		return
	}
	log := logger.For("mirror").With(slog.String("manifesto", statePath))

	root, gitDir, ok := findGitRepo(filepath.Dir(statePath))
	if !ok {
		return
	}
	rel, ok := relInside(root, statePath)
	if !ok {
		return
	}

	if err := addToInfoExclude(gitDir, "/"+rel); err != nil {
		log.Warn("não foi possível pôr o manifesto em .git/info/exclude", slog.String("erro", err.Error()))
	}

	if isTrackedByGit(root, rel) {
		log.Warn("o manifesto do espelho está versionado no git; info/exclude não basta para arquivo rastreado. "+
			"Mova o state_file para fora do repositório e depois rode 'git rm --cached' (ver README, seção do mirror.sync)",
			slog.String("repositorio", root))
	}
}

// findGitRepo sobe a partir de dir até achar a raiz de um repositório Git.
// Devolve a raiz e o diretório onde fica info/exclude (o diretório comum, no
// caso de worktrees).
func findGitRepo(dir string) (root, gitDir string, ok bool) {
	dir = filepath.Clean(dir)
	for {
		if gd, err := resolveGitDir(dir); err == nil {
			return dir, commonGitDir(gd), true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", false
		}
		dir = parent
	}
}

// resolveGitDir devolve o diretório .git de root, tratando .git como arquivo
// ("gitdir: ...") em worktrees e submódulos.
func resolveGitDir(root string) (string, error) {
	entry := filepath.Join(root, ".git")
	info, err := os.Stat(entry)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return entry, nil
	}
	content, err := os.ReadFile(entry) // #nosec G304 -- .git do repositório que contém o manifesto
	if err != nil {
		return "", err
	}
	target, found := strings.CutPrefix(strings.TrimSpace(string(content)), "gitdir:")
	if !found {
		return "", errors.New("arquivo .git em formato inesperado")
	}
	target = strings.TrimSpace(target)
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	return filepath.Clean(target), nil
}

// commonGitDir resolve o diretório comum de uma worktree (arquivo commondir);
// é nele que o Git lê info/exclude.
func commonGitDir(gitDir string) string {
	data, err := os.ReadFile(filepath.Join(gitDir, "commondir")) // #nosec G304 -- dentro do .git
	if err != nil {
		return gitDir
	}
	common := strings.TrimSpace(string(data))
	if !filepath.IsAbs(common) {
		common = filepath.Join(gitDir, common)
	}
	return filepath.Clean(common)
}

// addToInfoExclude acrescenta pattern a info/exclude se ainda não estiver lá.
func addToInfoExclude(gitDir, pattern string) error {
	path := filepath.Join(gitDir, "info", "exclude")
	data, err := os.ReadFile(path) // #nosec G304 -- dentro do .git
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == pattern {
			return nil
		}
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) // #nosec G304 -- dentro do .git
	if err != nil {
		return err
	}
	var buf strings.Builder
	if len(data) > 0 && data[len(data)-1] != '\n' {
		buf.WriteString("\n")
	}
	buf.WriteString("# manifesto do mirror.sync (estado local do WatchFlow)\n")
	buf.WriteString(pattern + "\n")
	if _, err := f.WriteString(buf.String()); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// isTrackedByGit informa se rel está no índice do repositório em root. Sem o
// binário do git, ou em caso de erro, responde false.
func isTrackedByGit(root, rel string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "--error-unmatch", "--", rel) // #nosec G204 -- argumentos fixos
	// Daemon sem console no Windows: sem isto, abriria uma janela a cada chamada.
	proc.HideConsole(cmd)
	return cmd.Run() == nil
}
