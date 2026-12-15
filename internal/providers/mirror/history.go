package mirror

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/watchflow/watchflow/internal/proc"
)

// maxHistoryConflicts limita quantos conflitos são levados ao histórico do Git
// por execução. Cada um custa alguns processos git; acima disso, a divergência
// não é a de uma nota editada em outro aparelho, e quem decide é o usuário.
const maxHistoryConflicts = 50

// resolveByHistory tenta resolver pelo histórico do Git os conflitos que a base
// de 3 vias não explica, e devolve os caminhos resolvidos.
//
// Com o daemon parado, as duas pastas podem avançar por pull em ritmos
// diferentes sem nunca ficarem iguais nesta máquina: outra máquina publica a
// nota nos dois repositórios e, depois, o celular a edita em um só. O manifesto
// fica sem base (ou com uma velha), e a mudança de um lado só parece conflito.
//
// O critério é estrito: um lado vence apenas se a versão atual do outro está no
// seu histórico e a recíproca é falsa. Assim, o conteúdo substituído está sempre
// guardado num commit do lado vencedor. Na dúvida (edições independentes, volta
// a uma versão antiga, pasta sem Git, remoção de um dos lados) o conflito fica.
//
// Ou todos os conflitos são resolvidos, ou o plano não muda: com um que seja
// real, o espelho para sem tocar no disco.
func resolveByHistory(ctx context.Context, plan *SyncPlan, dirA, dirB string, filesA, filesB map[string]string) []string {
	if len(plan.Conflicts) == 0 || len(plan.Conflicts) > maxHistoryConflicts {
		return nil
	}

	var toB, toA, resolved []string
	for _, c := range plan.Conflicts {
		hA, hB := filesA[c.RelPath], filesB[c.RelPath]
		if hA == "" || hB == "" {
			return nil
		}
		aBehind, err := historyHas(ctx, dirB, c.RelPath, dirA, hA)
		if err != nil {
			return nil
		}
		bBehind, err := historyHas(ctx, dirA, c.RelPath, dirB, hB)
		if err != nil || aBehind == bBehind {
			return nil
		}
		if aBehind {
			toA = append(toA, c.RelPath)
		} else {
			toB = append(toB, c.RelPath)
		}
		resolved = append(resolved, c.RelPath)
	}

	for _, rel := range toA {
		plan.NextState[rel] = filesB[rel]
	}
	for _, rel := range toB {
		plan.NextState[rel] = filesA[rel]
	}
	plan.CopyBtoA = append(plan.CopyBtoA, toA...)
	plan.CopyAtoB = append(plan.CopyAtoB, toB...)
	plan.Conflicts = nil
	return resolved
}

// historyHas informa se o conteúdo de rel em otherDir aparece em algum commit
// de rel alcançável pelo HEAD de repoDir. wantHash é o sha256 visto na
// varredura: se o arquivo mudou desde então, nada se conclui.
func historyHas(ctx context.Context, repoDir, rel, otherDir, wantHash string) (bool, error) {
	content, err := os.ReadFile(filepath.Join(otherDir, filepath.FromSlash(rel))) // #nosec G304 -- arquivo do espelho
	if err != nil {
		return false, err
	}
	if sum := sha256.Sum256(content); hex.EncodeToString(sum[:]) != wantHash {
		return false, fmt.Errorf("'%s' mudou durante o espelhamento", rel)
	}

	// --path aplica a conversão de fim de linha do repositório, para comparar
	// com o que o Git de fato guardou.
	out, err := gitOutput(ctx, repoDir, content, "hash-object", "--stdin", "--path="+rel)
	if err != nil {
		return false, err
	}
	blob := strings.TrimSpace(string(out))
	if blob == "" {
		return false, fmt.Errorf("hash-object sem saída para '%s'", rel)
	}

	// --full-history e -m: sem eles, o git omite versões que só existiram num
	// dos lados de um merge.
	out, err = gitOutput(ctx, repoDir, nil, "--literal-pathspecs", "log", "--format=", "--raw", "--no-abbrev",
		"--no-renames", "--full-history", "-m", "HEAD", "--", rel)
	if err != nil {
		return false, err
	}
	// Linha: ":<modo> <modo> <blob antigo> <blob novo> <status>\t<caminho>".
	for _, line := range strings.Split(string(out), "\n") {
		meta, _, _ := strings.Cut(line, "\t")
		if f := strings.Fields(meta); len(f) >= 5 && f[3] == blob {
			return true, nil
		}
	}
	return false, nil
}

func gitOutput(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...) // #nosec G204 -- argumentos fixos
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(stdin)
	proc.HideConsole(cmd)
	return cmd.Output()
}

// baseFromHistory procura, no histórico do Git de cada pasta, a versão de rel
// cujo sha256 (na forma da cópia de trabalho, com os filtros de fim de linha)
// é wantHash, a base do manifesto. Serve ao resolvedor externo, que precisa do
// conteúdo da base para mesclar; sem Git ou sem a versão, devolve false.
func baseFromHistory(ctx context.Context, dirs []string, rel, wantHash string) ([]byte, bool) {
	for _, dir := range dirs {
		out, err := gitOutput(ctx, dir, nil, "--literal-pathspecs", "log", "--format=", "--raw", "--no-abbrev",
			"--no-renames", "--full-history", "-m", "HEAD", "--", rel)
		if err != nil {
			continue
		}
		seen := map[string]bool{}
		tried := 0
		for _, line := range strings.Split(string(out), "\n") {
			meta, _, _ := strings.Cut(line, "\t")
			f := strings.Fields(meta)
			if len(f) < 5 {
				continue
			}
			// O log vem do mais novo ao mais antigo; a versão nova de cada
			// commit (f[3]) é a candidata. Blob só de zeros = arquivo removido.
			blob := f[3]
			if seen[blob] || strings.Trim(blob, "0") == "" {
				continue
			}
			seen[blob] = true
			if tried++; tried > maxBaseCandidates {
				break
			}
			content, err := gitOutput(ctx, dir, nil, "cat-file", "--filters", "--path="+rel, blob)
			if err != nil {
				continue
			}
			if sum := sha256.Sum256(content); hex.EncodeToString(sum[:]) == wantHash {
				return content, true
			}
		}
	}
	return nil, false
}
