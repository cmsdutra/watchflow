package mirror

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	// DefaultStateFile é o nome padrão do manifesto de hashes, relativo ao
	// diretório destino. O manifesto é estado local da máquina: dentro de um
	// repositório Git, o mirror.sync o põe em .git/info/exclude (ver gitexclude.go).
	DefaultStateFile = ".watchflow-mirror.json"

	currentManifestVersion = 1
)

// Manifest guarda o último hash SHA-256 conhecido de cada arquivo espelhado.
// As chaves usam sempre barra '/' (relativas às raízes) para portabilidade
// entre Linux e Windows.
type Manifest struct {
	Version int               `json:"version"`
	Files   map[string]string `json:"files"`
}

// NewManifest cria um manifesto vazio na versão corrente.
func NewManifest() *Manifest {
	return &Manifest{
		Version: currentManifestVersion,
		Files:   make(map[string]string),
	}
}

// LoadManifest lê o manifesto em path. Se o arquivo ainda não existir, retorna
// um manifesto vazio sem erro (primeira sincronização).
func LoadManifest(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return NewManifest(), nil
		}
		return nil, fmt.Errorf("falha ao ler manifesto '%s': %w", path, err)
	}

	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("manifesto '%s' corrompido ou JSON inválido: %w", path, err)
	}
	if m.Version != 0 && m.Version != currentManifestVersion {
		return nil, fmt.Errorf("versão de manifesto não suportada em '%s': %d", path, m.Version)
	}
	if m.Version == 0 {
		m.Version = currentManifestVersion
	}
	if m.Files == nil {
		m.Files = make(map[string]string)
	}
	return &m, nil
}

// SaveManifest grava o manifesto de forma determinística e atômica (arquivo
// temporário + rename no mesmo diretório) para nunca deixar JSON pela metade.
func SaveManifest(path string, m *Manifest) error {
	if m == nil {
		m = NewManifest()
	}
	if m.Version == 0 {
		m.Version = currentManifestVersion
	}
	if m.Files == nil {
		m.Files = make(map[string]string)
	}

	// json.MarshalIndent ordena chaves de mapa lexicograficamente em Go,
	// mantendo diffs limpos no Git.
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("falha ao serializar manifesto: %w", err)
	}
	data = append(data, '\n')

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("falha ao criar diretório do manifesto '%s': %w", path, err)
	}

	return writeFileAtomic(path, data, 0o644)
}

// hashFile calcula o SHA-256 em hexadecimal de um arquivo em disco.
func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// writeFileAtomic escreve dados num arquivo temporário no mesmo diretório e faz
// rename atômico para o destino final.
func writeFileAtomic(dest string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".watchflow-tmp-*")
	if err != nil {
		return fmt.Errorf("falha ao criar arquivo temporário em '%s': %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	if err := os.Rename(tmpName, dest); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// copyFileAtomic copia src para dest preservando permissões, usando escrita
// atômica via arquivo temporário no diretório de destino. Devolve o sha256 dos
// bytes efetivamente gravados em dest: se src mudar entre a varredura e a
// cópia, é este hash (e não o da varredura) que descreve o destino.
func copyFileAtomic(src, dest string) (string, error) {
	info, err := os.Stat(src)
	if err != nil {
		return "", err
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", err
	}

	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()

	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".watchflow-copy-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), in); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}

	if err := os.Rename(tmpName, dest); err != nil {
		return "", err
	}
	cleanup = false
	return hex.EncodeToString(h.Sum(nil)), nil
}
