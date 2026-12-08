package main

import (
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"

	"github.com/watchflow/watchflow/internal/config"
	"github.com/watchflow/watchflow/internal/tui/configedit"
)

var configEditCmd = &cobra.Command{
	Use:   "edit",
	Short: "Abre o config.yaml no modo Configuração da TUI",
	Long: `Abre o modo Configuração da TUI direto, sem o painel de monitoramento.
É o mesmo modo da tecla c em 'watchflow tui'.

Lê o arquivo local e não precisa do daemon. Mostra cada opção com o valor
efetivo (inclusive os padrões omitidos), a ajuda do campo, a situação das
pastas vigiadas (existe, é repositório Git, tem remoto) e os mesmos avisos de
'watchflow config validate --lint'.

Nesta versão a tela é somente leitura.

Atalhos:
  Tab        alterna entre navegação e formulário
  ↑ / ↓      navega
  r          relê o arquivo do disco
  Esc / q    sai`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if !isTerminal(os.Stdout) {
			return fmt.Errorf("'watchflow config edit' exige um terminal interativo; para scripts use 'watchflow config validate --lint'")
		}

		path := configPathOrDefault()
		if _, err := os.Stat(config.ExpandPath(path)); err != nil {
			return fmt.Errorf("arquivo de configuração não encontrado em '%s'", config.ExpandPath(path))
		}

		program := tea.NewProgram(configedit.New(path, true), tea.WithAltScreen())
		if _, err := program.Run(); err != nil {
			return fmt.Errorf("falha ao executar a interface: %w", err)
		}
		return nil
	},
}

func init() {
	configCmd.AddCommand(configEditCmd)
}
