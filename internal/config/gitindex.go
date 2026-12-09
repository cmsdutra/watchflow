package config

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
)

// Leitura mínima do índice do Git (.git/index), sem invocar o binário do git
// (ver repocheck.go): só o necessário para saber se um caminho está rastreado.

// gitRepoContaining sobe a partir da pasta de path até a raiz de um
// repositório Git e devolve a raiz e path relativo a ela (com '/').
func gitRepoContaining(path string) (root, rel string, ok bool) {
	dir := filepath.Dir(filepath.Clean(path))
	for {
		if IsGitRepo(dir) {
			r, err := filepath.Rel(dir, path)
			if err != nil || strings.HasPrefix(r, "..") {
				return "", "", false
			}
			return dir, filepath.ToSlash(r), true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", false
		}
		dir = parent
	}
}

// gitIndexTracks informa se rel (com '/') está no índice do repositório em
// root. Índice ilegível ou em formato desconhecido conta como "não rastreado":
// o lint só avisa quando tem certeza.
func gitIndexTracks(root, rel string) bool {
	gitDir, err := resolveGitDir(root)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(filepath.Join(gitDir, "index")) // #nosec G304 -- índice do repositório configurado
	if err != nil {
		return false
	}
	paths, ok := parseGitIndexPaths(data, gitHashLen(gitDir))
	if !ok {
		return false
	}
	for _, p := range paths {
		if p == rel {
			return true
		}
	}
	return false
}

// gitHashLen devolve o tamanho do hash dos objetos: 32 em repositórios
// SHA-256 (extensions.objectformat = sha256), 20 nos demais.
func gitHashLen(gitDir string) int {
	data, err := os.ReadFile(filepath.Join(gitDir, "config")) // #nosec G304 -- derivado da configuração
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			k, v, found := strings.Cut(strings.ToLower(strings.TrimSpace(line)), "=")
			if found && strings.TrimSpace(k) == "objectformat" && strings.TrimSpace(v) == "sha256" {
				return 32
			}
		}
	}
	return 20
}

// parseGitIndexPaths extrai os caminhos das entradas de um índice nas versões
// 2, 3 e 4 do formato (gitformat-index).
func parseGitIndexPaths(data []byte, hashLen int) ([]string, bool) {
	if len(data) < 12 || string(data[:4]) != "DIRC" {
		return nil, false
	}
	version := binary.BigEndian.Uint32(data[4:8])
	if version < 2 || version > 4 {
		return nil, false
	}
	count := binary.BigEndian.Uint32(data[8:12])
	fixed := 40 + hashLen + 2 // stat (10 × 4 bytes) + hash + flags

	paths := make([]string, 0, count)
	pos := 12
	prev := ""
	for i := uint32(0); i < count; i++ {
		start := pos
		if pos+fixed > len(data) {
			return nil, false
		}
		flags := binary.BigEndian.Uint16(data[pos+fixed-2 : pos+fixed])
		pos += fixed
		if version >= 3 && flags&0x4000 != 0 {
			pos += 2
		}
		if pos > len(data) {
			return nil, false
		}

		var name string
		if version == 4 {
			strip, n := binary.Uvarint(data[pos:])
			if n <= 0 || int(strip) > len(prev) {
				return nil, false
			}
			pos += n
			end := bytes.IndexByte(data[pos:], 0)
			if end < 0 {
				return nil, false
			}
			name = prev[:len(prev)-int(strip)] + string(data[pos:pos+end])
			pos += end + 1
		} else {
			end := bytes.IndexByte(data[pos:], 0)
			if end < 0 {
				return nil, false
			}
			name = string(data[pos : pos+end])
			pos += end + 1
			// Entradas v2/v3 são completadas com NULs até múltiplo de 8 bytes.
			for (pos-start)%8 != 0 {
				pos++
			}
		}
		paths = append(paths, name)
		prev = name
	}
	return paths, true
}
