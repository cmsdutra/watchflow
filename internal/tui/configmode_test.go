package tui

import (
	"context"
	"github.com/watchflow/watchflow/internal/ipc"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/watchflow/watchflow/internal/tui/configedit"
)

func TestConfigModeOpensAndCloses(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	body := "version: 1\nwatchers:\n  - name: \"cofre\"\n    path: \"" + filepath.ToSlash(dir) + "\"\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	var m tea.Model = New(Options{Client: &fakeClient{}, Events: fakeEvents{}, ConfigPath: cfgPath})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	if m.(Model).configMode == nil {
		t.Fatal("tecla c deveria abrir o modo Configuração")
	}
	view := m.View()
	if !strings.Contains(view, "Configuração") || !strings.Contains(view, "cofre") {
		t.Fatalf("tela do modo Configuração inesperada:\n%s", view)
	}

	// As teclas vão para o modo Configuração: 's' não pode disparar sync.
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
	if cmd != nil || m.(Model).configMode == nil {
		t.Fatal("'s' no modo Configuração não pode disparar sync nem fechar o modo")
	}

	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd == nil {
		t.Fatal("Esc deveria pedir o fechamento do modo")
	}
	msg := cmd()
	if _, ok := msg.(configedit.CloseMsg); !ok {
		t.Fatalf("esperava CloseMsg, veio %T", msg)
	}
	m, _ = m.Update(msg)
	if m.(Model).configMode != nil || m.(Model).quitting {
		t.Fatal("CloseMsg deveria voltar ao monitoramento sem sair")
	}
}

func TestConfigModeWithoutPath(t *testing.T) {
	var m tea.Model = New(Options{Client: &fakeClient{}, Events: fakeEvents{}})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	if m.(Model).configMode != nil || !strings.Contains(m.(Model).feedback, "desconhecido") {
		t.Fatalf("sem ConfigPath o atalho deveria só avisar; feedback=%q", m.(Model).feedback)
	}
}

// reloadingClient é um fakeClient que também recarrega a configuração, como
// o ipc.Client.
type reloadingClient struct {
	fakeClient
	reloads int
}

func (c *reloadingClient) Reload(context.Context) (*ipc.ReloadResponse, error) {
	c.reloads++
	return &ipc.ReloadResponse{Success: true, WatchersUpdated: []string{"cofre"}}, nil
}

func TestConfigModeSaveReloadsThroughMonitoringClient(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	body := "version: 1\nwatchers:\n  - name: \"cofre\"\n    path: \"" + filepath.ToSlash(dir) + "\"\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	client := &reloadingClient{}
	var m tea.Model = New(Options{Client: client, Events: fakeEvents{}, ConfigPath: cfgPath})
	keys := []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune("c")},
		{Type: tea.KeyDown}, {Type: tea.KeyTab}, // Notificações → formulário
		{Type: tea.KeySpace, Runes: []rune(" ")}, // alterna 'enabled'
		{Type: tea.KeyRunes, Runes: []rune("w")},
		{Type: tea.KeyRunes, Runes: []rune("s")},
	}
	var cmd tea.Cmd
	for _, k := range keys {
		m, cmd = m.Update(k)
	}
	if cmd == nil {
		t.Fatal("salvar deveria disparar o reload")
	}
	m, _ = m.Update(cmd())
	if client.reloads != 1 {
		t.Fatalf("reload chamado %d vez(es)", client.reloads)
	}
	if !strings.Contains(m.View(), "salvo e recarregado") {
		t.Fatalf("resposta do reload não chegou ao modo Configuração:\n%s", m.View())
	}
}
