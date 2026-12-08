package main

import (
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"

	"github.com/watchflow/watchflow/internal/config"
	"github.com/watchflow/watchflow/internal/ipc"
	"github.com/watchflow/watchflow/internal/tui/configedit"
)

var configEditCmd = &cobra.Command{
	Use:   "edit",
	Short: "Abre o config.yaml no modo Configuração da TUI",
	Long: `Abre o modo Configuração da TUI direto, sem o painel de monitoramento.
É o mesmo modo da tecla c em 'watchflow tui'.

Edita o arquivo local e não precisa do daemon. Mostra cada opção com o valor
efetivo (inclusive os padrões omitidos), a ajuda do campo, a situação das
pastas vigiadas (existe, é repositório Git, tem remoto) e os mesmos avisos de
'watchflow config validate --lint', recalculados a cada alteração.

Ao salvar (w), o rascunho é validado com as regras do daemon, o diff aparece
para confirmação, o arquivo anterior fica em config.yaml.bak e, se o daemon
estiver no ar, a configuração é recarregada. Se o arquivo tiver mudado no
disco desde que foi aberto, a tela avisa antes de sobrescrever.

Atalhos:
  Tab          alterna entre navegação e formulário
  ↑ / ↓        navega
  ⏎            edita o campo (texto, duração, número), abre a lista de
               pipelines de um watcher, o editor de uma lista (ignore,
               include, exclude) ou o formulário de um passo
  Espaço       alterna um booleano
  ← / →        percorre as opções de um campo de escolha
  x            volta o campo ao padrão
  n / d        cria / remove o watcher ou pipeline selecionado (na navegação)
  a / d        adiciona / remove um passo (no pipeline)
  K / J        sobe / desce o passo ou o item de lista selecionado
  w            salva
  u            desfaz a última alteração
  r            relê o arquivo do disco
  Esc / q      sai (pede confirmação se houver alterações)`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if !isTerminal(os.Stdout) {
			return fmt.Errorf("'watchflow config edit' exige um terminal interativo; para scripts use 'watchflow config validate --lint'")
		}

		path := configPathOrDefault()
		if _, err := os.Stat(config.ExpandPath(path)); err != nil {
			return fmt.Errorf("arquivo de configuração não encontrado em '%s'", config.ExpandPath(path))
		}

		model := configedit.New(path, configedit.Options{
			Standalone: true,
			Reloader:   ipc.NewClient(resolveSocketPath()),
		})
		program := tea.NewProgram(model, tea.WithAltScreen())
		if _, err := program.Run(); err != nil {
			return fmt.Errorf("falha ao executar a interface: %w", err)
		}
		return nil
	},
}

func init() {
	configCmd.AddCommand(configEditCmd)
}
