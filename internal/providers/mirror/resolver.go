package mirror

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/watchflow/watchflow/internal/proc"
)

// Resolvedor externo de conflitos do espelho.
//
// Quando o plano de 3 vias acusa conflitos que o histórico do Git não explica,
// o mirror.sync pode entregá-los a um programa escolhido por quem instala
// (parâmetro conflict_resolver). O WatchFlow não conhece regra nenhuma: ele
// grava um pedido (request.json) com as versões de cada lado, roda o programa
// e lê a resposta (response.json), que precisa seguir o protocolo abaixo.
//
// Garantias, todas do lado do WatchFlow, valham quais forem as regras:
//   - tudo ou nada: se o programa falhar, estourar o tempo, responder fora do
//     protocolo ou pedir "halt" para um só conflito, o espelho para como antes
//     (CONFLICT_HALTED), sem tocar no disco;
//   - as versões de cada lado, a base e a resposta ficam guardadas na pasta do
//     pedido, que não é apagada (backup e auditoria);
//   - antes de gravar, cada lado é conferido de novo: se mudou depois da
//     varredura, nada é gravado e o job é refeito (erro transitório);
//   - o resolvedor só escreve na pasta do pedido; quem grava nas duas pontas
//     é o WatchFlow, e só nos caminhos do conflito ou em arquivos novos que o
//     espelho cobre.

// ResolverProtocol identifica a versão do protocolo em pedido e resposta.
const ResolverProtocol = "watchflow.conflict-resolver/1"

// Ações aceitas na resposta do resolvedor.
const (
	ActionTakeA  = "take_a" // a versão de A (ou a remoção, se A não tem o arquivo) vale para os dois lados
	ActionTakeB  = "take_b" // idem, com B
	ActionWrite  = "write"  // o conteúdo de 'file' (na pasta do pedido) vale para os dois lados
	ActionDelete = "delete" // o arquivo sai dos dois lados
	ActionHalt   = "halt"   // não resolver: o espelho para em conflito
)

const (
	defaultResolverTimeout = 60 * time.Second
	// resolverStderrLimit limita quanto do stderr do resolvedor vai para a mensagem de erro.
	resolverStderrLimit = 2000
	// resolverRetention é por quanto tempo as pastas de pedidos antigos são guardadas.
	resolverRetention = 30 * 24 * time.Hour
	// maxBaseCandidates limita quantas versões do histórico são lidas para achar a base.
	maxBaseCandidates = 50
)

// ResolverRequest é o conteúdo de request.json.
type ResolverRequest struct {
	Protocol  string             `json:"protocol"`
	CreatedAt string             `json:"created_at"`
	Watcher   string             `json:"watcher,omitempty"`
	Workdir   string             `json:"workdir"`
	SideA     ResolverSide       `json:"a"`
	SideB     ResolverSide       `json:"b"`
	Conflicts []ResolverConflict `json:"conflicts"`
}

// ResolverSide descreve uma das pastas do par. A é a pasta do watcher que
// disparou o espelho; B é o target do passo.
type ResolverSide struct {
	Root string `json:"root"`
}

// ResolverConflict é um conflito do pedido.
type ResolverConflict struct {
	ID     string           `json:"id"`
	Path   string           `json:"path"`
	Kind   ConflictKind     `json:"kind"`
	Reason string           `json:"reason"`
	Base   *ResolverVersion `json:"base"`
	A      *ResolverVersion `json:"a"`
	B      *ResolverVersion `json:"b"`
}

// ResolverVersion é uma versão do arquivo. Nil (null no JSON) = o arquivo não
// existe nesse lado (ou não havia base). File é relativo à pasta do pedido e
// fica vazio quando só o hash é conhecido (base que não se achou no histórico).
type ResolverVersion struct {
	SHA256 string `json:"sha256"`
	File   string `json:"file,omitempty"`
}

// ResolverResponse é o conteúdo de response.json.
type ResolverResponse struct {
	Protocol  string             `json:"protocol"`
	Decisions []ResolverDecision `json:"decisions"`
}

// ResolverDecision é a decisão para um conflito do pedido.
type ResolverDecision struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Action string `json:"action"`
	// File: conteúdo final, relativo à pasta do pedido (só em "write").
	File string `json:"file,omitempty"`
	// ExtraFiles: arquivos novos gravados nos dois lados (ex.: cópia de conflito).
	ExtraFiles []ResolverExtraFile `json:"extra_files,omitempty"`
	// Rule e Note são informativos: vão para o log.
	Rule string `json:"rule,omitempty"`
	Note string `json:"note,omitempty"`
}

// ResolverExtraFile é um arquivo novo pedido pelo resolvedor.
type ResolverExtraFile struct {
	Path string `json:"path"`
	File string `json:"file"`
}

// resolvedWrite é uma gravação a fazer nos dois lados: src (na pasta do
// pedido) vai para rel; src vazio = remover rel.
type resolvedWrite struct {
	rel string
	src string
}

// resolverOutcome é o resultado validado de uma rodada do resolvedor.
type resolverOutcome struct {
	workdir string
	writes  []resolvedWrite
	// expected guarda, por caminho de conflito, o hash que cada lado tinha na
	// varredura ("" = ausente), para a conferência antes de gravar.
	expected map[string][2]string
	summary  []string
}

// ErrResolverHalted indica que o resolvedor não resolveu (falha ou "halt").
var ErrResolverHalted = errors.New("resolvedor de conflitos não resolveu")

// resolverWorkRoot escolhe onde ficam as pastas dos pedidos: ao lado do
// manifesto, se ele estiver fora das duas pastas do par; senão, na pasta
// temporária do sistema. Nunca dentro do par, para não ser espelhado nem
// versionado.
func resolverWorkRoot(statePath, dirA, dirB string) string {
	stateDir := filepath.Dir(statePath)
	if !isWithin(stateDir, dirA) && !isWithin(stateDir, dirB) {
		return filepath.Join(stateDir, "conflict-resolver")
	}
	return filepath.Join(os.TempDir(), "watchflow-conflict-resolver")
}

func isWithin(path, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// runConflictResolver monta o pedido, roda o resolvedor e valida a resposta.
// Erro com ErrResolverHalted = o espelho deve parar em conflito; outro erro
// com transient=true = refazer o job (arquivo mudou durante a leitura).
func runConflictResolver(ctx context.Context, params *parsedParams, watcher, statePath, dirA, dirB string,
	conflicts []Conflict, base, filesA, filesB map[string]string, matcher *Matcher,
) (out *resolverOutcome, transient bool, err error) {
	workRoot := resolverWorkRoot(statePath, dirA, dirB)
	pruneOldResolverDirs(workRoot, time.Now().Add(-resolverRetention))

	workdir, err := newResolverWorkdir(workRoot)
	if err != nil {
		return nil, false, fmt.Errorf("%w: pasta do pedido: %v", ErrResolverHalted, err)
	}

	req := ResolverRequest{
		Protocol:  ResolverProtocol,
		CreatedAt: time.Now().Format(time.RFC3339),
		Watcher:   watcher,
		Workdir:   workdir,
		SideA:     ResolverSide{Root: dirA},
		SideB:     ResolverSide{Root: dirB},
	}
	expected := make(map[string][2]string, len(conflicts))
	byID := make(map[string]ResolverConflict, len(conflicts))

	for i, c := range conflicts {
		id := fmt.Sprintf("c%03d", i+1)
		rc := ResolverConflict{ID: id, Path: c.RelPath, Kind: c.Kind, Reason: c.Reason}
		hA, hB := filesA[c.RelPath], filesB[c.RelPath]
		if rc.A, err = snapshotSide(dirA, c.RelPath, hA, workdir, id+"/a"); err != nil {
			return nil, true, err
		}
		if rc.B, err = snapshotSide(dirB, c.RelPath, hB, workdir, id+"/b"); err != nil {
			return nil, true, err
		}
		if hBase := base[c.RelPath]; hBase != "" {
			rc.Base = &ResolverVersion{SHA256: hBase}
			if content, ok := baseFromHistory(ctx, []string{dirA, dirB}, c.RelPath, hBase); ok {
				if err := writeWorkFile(workdir, id+"/base", content); err != nil {
					return nil, false, fmt.Errorf("%w: %v", ErrResolverHalted, err)
				}
				rc.Base.File = id + "/base"
			}
		}
		expected[c.RelPath] = [2]string{hA, hB}
		byID[id] = rc
		req.Conflicts = append(req.Conflicts, rc)
	}

	reqPath := filepath.Join(workdir, "request.json")
	respPath := filepath.Join(workdir, "response.json")
	data, err := json.MarshalIndent(req, "", "  ")
	if err != nil {
		return nil, false, fmt.Errorf("%w: %v", ErrResolverHalted, err)
	}
	if err := os.WriteFile(reqPath, data, 0o600); err != nil {
		return nil, false, fmt.Errorf("%w: %v", ErrResolverHalted, err)
	}

	if err := execResolver(ctx, params, dirA, reqPath, respPath); err != nil {
		return nil, false, err
	}

	raw, err := os.ReadFile(respPath) // #nosec G304 -- arquivo da pasta do pedido
	if err != nil {
		return nil, false, fmt.Errorf("%w: resposta ausente (%s): %v", ErrResolverHalted, respPath, err)
	}
	var resp ResolverResponse
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&resp); err != nil {
		return nil, false, fmt.Errorf("%w: resposta fora do protocolo: %v", ErrResolverHalted, err)
	}

	writes, summary, err := validateResolverResponse(&resp, req, byID, workdir, filesA, filesB, matcher)
	if err != nil {
		return nil, false, fmt.Errorf("%w: %v", ErrResolverHalted, err)
	}
	return &resolverOutcome{workdir: workdir, writes: writes, expected: expected, summary: summary}, false, nil
}

// execResolver roda o comando: argumentos configurados + caminho do pedido +
// caminho da resposta. Os mesmos caminhos vão nas variáveis de ambiente.
func execResolver(ctx context.Context, params *parsedParams, dirA, reqPath, respPath string) error {
	timeout := params.resolverTimeout
	if timeout <= 0 {
		timeout = defaultResolverTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	argv := append([]string{}, params.resolver...)
	argv[0] = expandHome(argv[0])
	argv = append(argv, reqPath, respPath)

	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...) // #nosec G204 -- comando escolhido por quem instala
	cmd.Dir = dirA
	cmd.Env = append(os.Environ(),
		"WATCHFLOW_CONFLICT_REQUEST="+reqPath,
		"WATCHFLOW_CONFLICT_RESPONSE="+respPath,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	proc.HideConsole(cmd)

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > resolverStderrLimit {
			msg = msg[:resolverStderrLimit] + "…"
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%w: tempo esgotado (%s)", ErrResolverHalted, timeout)
		}
		if msg != "" {
			return fmt.Errorf("%w: %v: %s", ErrResolverHalted, err, msg)
		}
		return fmt.Errorf("%w: %v", ErrResolverHalted, err)
	}
	return nil
}

// validateResolverResponse confere a resposta inteira antes de qualquer
// gravação e a traduz em gravações nos dois lados.
func validateResolverResponse(resp *ResolverResponse, req ResolverRequest, byID map[string]ResolverConflict,
	workdir string, filesA, filesB map[string]string, matcher *Matcher,
) ([]resolvedWrite, []string, error) {
	if resp.Protocol != ResolverProtocol {
		return nil, nil, fmt.Errorf("protocolo '%s' na resposta; esperado '%s'", resp.Protocol, ResolverProtocol)
	}
	if len(resp.Decisions) != len(req.Conflicts) {
		return nil, nil, fmt.Errorf("%d decisões para %d conflitos", len(resp.Decisions), len(req.Conflicts))
	}

	seen := map[string]bool{}
	claimed := map[string]bool{} // caminhos já escritos por esta resposta
	for _, c := range req.Conflicts {
		claimed[c.Path] = true
	}

	var writes []resolvedWrite
	var summary []string
	for _, d := range resp.Decisions {
		c, ok := byID[d.ID]
		if !ok {
			return nil, nil, fmt.Errorf("decisão para id desconhecido '%s'", d.ID)
		}
		if seen[d.ID] {
			return nil, nil, fmt.Errorf("duas decisões para '%s'", d.ID)
		}
		seen[d.ID] = true
		if d.Path != c.Path {
			return nil, nil, fmt.Errorf("decisão '%s' aponta '%s', mas o conflito é '%s'", d.ID, d.Path, c.Path)
		}

		switch d.Action {
		case ActionHalt:
			return nil, nil, fmt.Errorf("o resolvedor manteve o conflito em '%s'%s%s", c.Path, ruleSuffix(d.Rule), noteSuffix(d.Note))
		case ActionTakeA:
			writes = append(writes, resolvedWrite{rel: c.Path, src: versionFile(workdir, c.A)})
		case ActionTakeB:
			writes = append(writes, resolvedWrite{rel: c.Path, src: versionFile(workdir, c.B)})
		case ActionDelete:
			writes = append(writes, resolvedWrite{rel: c.Path})
		case ActionWrite:
			src, err := workFile(workdir, d.File)
			if err != nil {
				return nil, nil, fmt.Errorf("decisão '%s': %v", d.ID, err)
			}
			writes = append(writes, resolvedWrite{rel: c.Path, src: src})
		default:
			return nil, nil, fmt.Errorf("decisão '%s': ação desconhecida '%s'", d.ID, d.Action)
		}
		if d.Action != ActionWrite && d.File != "" {
			return nil, nil, fmt.Errorf("decisão '%s': 'file' só vale com a ação write", d.ID)
		}

		for _, x := range d.ExtraFiles {
			rel, err := cleanExtraPath(x.Path)
			if err != nil {
				return nil, nil, fmt.Errorf("decisão '%s': %v", d.ID, err)
			}
			if claimed[rel] || filesA[rel] != "" || filesB[rel] != "" {
				return nil, nil, fmt.Errorf("decisão '%s': arquivo extra '%s' já existe ou é pedido duas vezes", d.ID, rel)
			}
			if !matcher.MatchFile(rel) {
				return nil, nil, fmt.Errorf("decisão '%s': arquivo extra '%s' fica fora do espelho (include/exclude)", d.ID, rel)
			}
			src, err := workFile(workdir, x.File)
			if err != nil {
				return nil, nil, fmt.Errorf("decisão '%s': %v", d.ID, err)
			}
			claimed[rel] = true
			writes = append(writes, resolvedWrite{rel: rel, src: src})
		}

		line := fmt.Sprintf("%s: %s", c.Path, d.Action)
		if d.Rule != "" {
			line += " (" + d.Rule + ")"
		}
		if len(d.ExtraFiles) > 0 {
			line += fmt.Sprintf(" +%d arquivo(s)", len(d.ExtraFiles))
		}
		summary = append(summary, line)
	}
	return writes, summary, nil
}

func ruleSuffix(rule string) string {
	if rule == "" {
		return ""
	}
	return " (" + rule + ")"
}

func noteSuffix(note string) string {
	if note == "" {
		return ""
	}
	return ": " + note
}

// versionFile devolve o arquivo da versão na pasta do pedido, ou "" se o lado
// não tem o arquivo (take de um lado ausente = remoção).
func versionFile(workdir string, v *ResolverVersion) string {
	if v == nil || v.File == "" {
		return ""
	}
	return filepath.Join(workdir, filepath.FromSlash(v.File))
}

// workFile resolve um arquivo da resposta, que precisa estar dentro da pasta
// do pedido e ser um arquivo comum.
func workFile(workdir, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", fmt.Errorf("'file' vazio")
	}
	if filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return "", fmt.Errorf("'file' precisa ser relativo à pasta do pedido: '%s'", rel)
	}
	full := filepath.Join(workdir, filepath.FromSlash(rel))
	if !isWithin(full, workdir) {
		return "", fmt.Errorf("'file' sai da pasta do pedido: '%s'", rel)
	}
	info, err := os.Lstat(full)
	if err != nil {
		return "", fmt.Errorf("'file' não encontrado: '%s'", rel)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("'file' não é um arquivo comum: '%s'", rel)
	}
	return full, nil
}

// cleanExtraPath valida o caminho de um arquivo extra: relativo, com '/', sem
// subir de pasta.
func cleanExtraPath(p string) (string, error) {
	if strings.TrimSpace(p) == "" || strings.Contains(p, `\`) || strings.HasPrefix(p, "/") || filepath.VolumeName(p) != "" {
		return "", fmt.Errorf("caminho extra inválido '%s' (use relativo, com '/')", p)
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(p)))
	if clean != p || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("caminho extra inválido '%s'", p)
	}
	return clean, nil
}

// snapshotSide copia a versão de um lado para a pasta do pedido e confere que
// é a mesma da varredura.
func snapshotSide(root, rel, wantHash, workdir, name string) (*ResolverVersion, error) {
	if wantHash == "" {
		return nil, nil
	}
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) // #nosec G304 -- arquivo do espelho
	if err != nil {
		return nil, fmt.Errorf("'%s' mudou durante o espelhamento: %v", rel, err)
	}
	if sum := sha256.Sum256(content); hex.EncodeToString(sum[:]) != wantHash {
		return nil, fmt.Errorf("'%s' mudou durante o espelhamento", rel)
	}
	if err := writeWorkFile(workdir, name, content); err != nil {
		return nil, err
	}
	return &ResolverVersion{SHA256: wantHash, File: name}, nil
}

func writeWorkFile(workdir, name string, content []byte) error {
	full := filepath.Join(workdir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return err
	}
	return os.WriteFile(full, content, 0o600)
}

func newResolverWorkdir(root string) (string, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	var rnd [3]byte
	_, _ = rand.Read(rnd[:])
	dir := filepath.Join(root, time.Now().Format("20060102-150405")+"-"+hex.EncodeToString(rnd[:]))
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// pruneOldResolverDirs apaga as pastas de pedidos mais velhas que limit.
func pruneOldResolverDirs(root string, limit time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(limit) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(root, e.Name()))
	}
}

// verifyResolverTargets confere, antes de gravar, que os dois lados de cada
// conflito ainda estão como na varredura e que os arquivos extras continuam
// ausentes. Qualquer diferença = nada é gravado.
func verifyResolverTargets(out *resolverOutcome, dirA, dirB string) error {
	for _, w := range out.writes {
		want, isConflict := out.expected[w.rel]
		for i, root := range []string{dirA, dirB} {
			path := filepath.Join(root, filepath.FromSlash(w.rel))
			got, err := hashFile(path)
			if errors.Is(err, os.ErrNotExist) {
				got, err = "", nil
			}
			if err != nil {
				return fmt.Errorf("falha ao reler '%s': %v", w.rel, err)
			}
			wantHash := ""
			if isConflict {
				wantHash = want[i]
			}
			if got != wantHash {
				return fmt.Errorf("'%s' mudou enquanto o resolvedor decidia", w.rel)
			}
		}
	}
	return nil
}

// applyResolverWrites grava as decisões nos dois lados e atualiza o próximo
// manifesto com o hash dos bytes de fato gravados.
func applyResolverWrites(out *resolverOutcome, dirA, dirB string, params *parsedParams, next map[string]string) ([]string, error) {
	sort.SliceStable(out.writes, func(i, j int) bool { return out.writes[i].rel < out.writes[j].rel })
	var affected []string
	for _, w := range out.writes {
		if w.src == "" {
			for _, root := range []string{dirA, dirB} {
				dst := filepath.Join(root, filepath.FromSlash(w.rel))
				if err := applyDelete(dst, root, params.pruneEmptyDirs, params.suppressEcho); err != nil {
					return affected, fmt.Errorf("falha ao remover '%s': %v", w.rel, err)
				}
			}
			delete(next, w.rel)
			affected = append(affected, w.rel)
			continue
		}
		var copied string
		for _, root := range []string{dirA, dirB} {
			dst := filepath.Join(root, filepath.FromSlash(w.rel))
			h, err := applyCopy(w.src, dst, params.suppressEcho)
			if err != nil {
				return affected, fmt.Errorf("falha ao gravar '%s': %v", w.rel, err)
			}
			copied = h
		}
		next[w.rel] = copied
		affected = append(affected, w.rel)
	}
	return affected, nil
}
