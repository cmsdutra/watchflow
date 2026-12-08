package configedit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/watchflow/watchflow/internal/config"
	"github.com/watchflow/watchflow/internal/ipc"
)

// reloadTimeout limita a espera pelo daemon depois de salvar.
const reloadTimeout = 5 * time.Second

// reloadDoneMsg traz a resposta do daemon ao reload feito depois de salvar.
type reloadDoneMsg struct {
	res *ipc.ReloadResponse
	err error
}

// startSave inicia o salvamento: valida, confere se o arquivo mudou no disco
// e mostra o diff para confirmar.
func (m Model) startSave() (tea.Model, tea.Cmd) {
	if !m.Dirty() {
		return m.say("nada a salvar"), nil
	}

	if m.doc.loadErr != nil {
		navPath, rowPath := locateError(m.doc, m.doc.loadErr)
		if navPath != nil {
			m = m.selectPath(navPath, rowPath)
		}
		return m.fail("não salvo: " + m.doc.loadErr.Error()), nil
	}

	disk, err := os.ReadFile(m.path) // #nosec G304 -- caminho da configuração do próprio usuário
	if err != nil && !os.IsNotExist(err) {
		return m.fail("falha ao conferir o arquivo no disco: " + err.Error()), nil
	}
	if sha256.Sum256(disk) != m.doc.diskHash {
		m.mode = modeConflict
		return m, nil
	}
	return m.showDiff(), nil
}

// showDiff abre a confirmação com as diferenças entre o arquivo lido e o que
// será gravado. O rascunho é aplicado sobre o arquivo original só nas linhas
// alteradas (config.PreserveFormatting), então o diff mostra exatamente o que
// muda no disco.
func (m Model) showDiff() Model {
	encoded := m.doc.encoded()
	m.pending = config.PreserveFormatting(m.doc.diskData, m.doc.baseline, encoded)
	m.reformats = bytes.Equal(m.pending, encoded) && !bytes.Equal(m.doc.diskData, m.doc.baseline)
	m.diff = lineDiff(string(m.doc.diskData), string(m.pending))
	m.diffScroll = 0
	m.mode = modeDiff
	return m
}

// reformatNote avisa quando não foi possível aplicar só as linhas alteradas
// e o arquivo vai ser regravado inteiro pelo encoder do yaml.v3 (que remove
// linhas em branco e realinha comentários à direita).
func (m Model) reformatNote() string {
	if !m.reformats {
		return ""
	}
	return "Não foi possível alterar só as linhas editadas: o arquivo será regravado pelo encoder YAML. Os comentários ficam, mas linhas em branco entre seções podem sumir."
}

func (m Model) handleDiffKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch strings.ToLower(msg.String()) {
	case "up", "k":
		m.diffScroll = maxInt(m.diffScroll-1, 0)
	case "down", "j":
		m.diffScroll = minInt(m.diffScroll+1, maxInt(len(m.diff)-1, 0))
	case "pgup":
		m.diffScroll = maxInt(m.diffScroll-10, 0)
	case "pgdown", " ":
		m.diffScroll = minInt(m.diffScroll+10, maxInt(len(m.diff)-1, 0))
	case "s", "y", "enter":
		return m.writeFile()
	case "n", "esc":
		m.mode = modeBrowse
	case "ctrl+c":
		return m, tea.Quit
	}
	return m, nil
}

func (m Model) handleConflictKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch strings.ToLower(msg.String()) {
	case "r":
		m = m.reload()
		if m.fatal == nil {
			m = m.say("rascunho descartado; arquivo relido do disco")
		}
	case "o":
		return m.showDiff(), nil
	case "n", "esc":
		m.mode = modeBrowse
	case "ctrl+c":
		return m, tea.Quit
	}
	return m, nil
}

// writeFile grava o rascunho (com .bak) e pede o reload ao daemon.
func (m Model) writeFile() (tea.Model, tea.Cmd) {
	m.mode = modeBrowse
	data := m.pending
	backup, err := config.SaveConfigFile(m.path, data)
	if err != nil {
		return m.fail("não salvo: " + err.Error()), nil
	}

	// O arquivo gravado passa a ser a nova referência.
	m.doc.diskData = data
	m.doc.diskHash = sha256.Sum256(data)
	m.doc.baseline = m.doc.encoded()
	m.undo = nil
	m.pending = nil

	saved := "salvo"
	if backup != "" {
		saved += " (cópia anterior em " + backup + ")"
	}
	if m.opts.Reloader == nil {
		return m.say(saved + "; rode 'watchflow reload' para aplicar"), nil
	}

	reloader := m.opts.Reloader
	m = m.say(saved + "; recarregando o daemon…")
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), reloadTimeout)
		defer cancel()
		res, err := reloader.Reload(ctx)
		return reloadDoneMsg{res: res, err: err}
	}
}

func (m Model) handleReloadDone(msg reloadDoneMsg) Model {
	if msg.err != nil {
		return m.fail(fmt.Sprintf("salvo, mas o daemon não foi recarregado (%v); rode 'watchflow reload' quando ele estiver no ar", msg.err))
	}
	return m.say(describeReload(msg.res))
}

// describeReload resume a resposta do daemon numa linha.
func describeReload(res *ipc.ReloadResponse) string {
	if res == nil {
		return "salvo e recarregado"
	}
	var parts []string
	if len(res.WatchersAdded) > 0 {
		parts = append(parts, "+"+strings.Join(res.WatchersAdded, ", +"))
	}
	if len(res.WatchersRemoved) > 0 {
		parts = append(parts, "-"+strings.Join(res.WatchersRemoved, ", -"))
	}
	if len(res.WatchersUpdated) > 0 {
		parts = append(parts, "~"+strings.Join(res.WatchersUpdated, ", ~"))
	}
	var pparts []string
	if len(res.PipelinesAdded) > 0 {
		pparts = append(pparts, "+"+strings.Join(res.PipelinesAdded, ", +"))
	}
	if len(res.PipelinesRemoved) > 0 {
		pparts = append(pparts, "-"+strings.Join(res.PipelinesRemoved, ", -"))
	}
	if len(res.PipelinesUpdated) > 0 {
		pparts = append(pparts, "~"+strings.Join(res.PipelinesUpdated, ", ~"))
	}

	text := "salvo e recarregado"
	var groups []string
	if len(parts) > 0 {
		groups = append(groups, "watchers "+strings.Join(parts, " "))
	}
	if len(pparts) > 0 {
		groups = append(groups, "pipelines "+strings.Join(pparts, " "))
	}
	if res.NotificationsChanged {
		groups = append(groups, "notificações")
	}
	if len(groups) > 0 {
		text += ": " + strings.Join(groups, "; ")
	}
	if len(res.NeedsRestart) > 0 {
		text += ". Reinicie o serviço para aplicar: " + strings.Join(res.NeedsRestart, ", ")
	}
	return text
}

var (
	reQuoted    = regexp.MustCompile(`'([^']+)'`)
	reStep      = regexp.MustCompile(`step (\d+)`)
	reWatcherAt = regexp.MustCompile(`watcher no índice (\d+)`)
)

// locateError traduz um erro de validação do daemon no item da navegação e,
// se possível, na linha do formulário a que ele se refere. As mensagens de
// Validate seguem o formato "seção 'x' inválida: watcher 'nome': campo...".
func locateError(d *document, err error) (navPath, rowPath config.NodePath) {
	msg := err.Error()
	// rest é o trecho em que se procura o campo: depois do nome do item,
	// para que um watcher chamado "path-sync" não pareça erro em 'path'.
	_, rest, _ := strings.Cut(msg, "inválida: ")

	var sec *config.Section
	switch {
	case strings.Contains(msg, "seção 'daemon'"):
		navPath, sec = config.NodePath{"daemon"}, &config.DaemonSection
	case strings.Contains(msg, "seção 'notifications'"):
		navPath, sec = config.NodePath{"notifications"}, &config.NotificationsSection
	case strings.Contains(msg, "seção 'watchers'"):
		sec = &config.WatcherSection
		navPath = config.NodePath{"watchers"}
		if mm := reWatcherAt.FindStringSubmatch(msg); mm != nil {
			idx, _ := strconv.Atoi(mm[1])
			navPath = config.NodePath{"watchers", idx}
		} else if name, after := quotedAfter(rest, "watcher "); name != "" {
			rest = after
			if idx := config.FindSeqItemByKey(d.doc, config.NodePath{"watchers"}, "name", name); idx >= 0 {
				navPath = config.NodePath{"watchers", idx}
			}
		}
		if strings.Contains(rest, "pipeline") && !strings.Contains(rest, "pull_interval") {
			return navPath, navPath.Child("pipelines")
		}
	case strings.Contains(msg, "seção 'pipelines'"):
		sec = &config.PipelineSection
		navPath = config.NodePath{"pipelines"}
		if name, after := quotedAfter(rest, "pipeline "); name != "" {
			rest = after
			navPath = config.NodePath{"pipelines", name}
			if mm := reStep.FindStringSubmatch(rest); mm != nil {
				n, _ := strconv.Atoi(mm[1])
				return navPath, navPath.Child("steps").Child(n - 1)
			}
		}
	default:
		return nil, nil
	}

	// O campo é a chave registrada citada primeiro (em "max_wait (10s) não
	// pode ser menor que debounce", o erro é de max_wait); no empate de
	// posição, vale a chave mais longa.
	best, bestPos := "", len(rest)+1
	for _, f := range sec.Fields {
		pos := strings.Index(rest, f.Key)
		if pos < 0 {
			continue
		}
		if pos < bestPos || (pos == bestPos && len(f.Key) > len(best)) {
			best, bestPos = f.Key, pos
		}
	}
	if best != "" {
		rowPath = navPath.Child(best)
	}
	return navPath, rowPath
}

// quotedAfter acha prefix seguido de um texto entre aspas simples e devolve
// esse texto e o restante da mensagem depois dele.
func quotedAfter(msg, prefix string) (string, string) {
	i := strings.Index(msg, prefix+"'")
	if i < 0 {
		return "", msg
	}
	loc := reQuoted.FindStringSubmatchIndex(msg[i:])
	if loc == nil {
		return "", msg
	}
	return msg[i+loc[2] : i+loc[3]], msg[i+loc[1]:]
}
