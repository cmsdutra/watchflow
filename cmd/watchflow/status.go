package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/watchflow/watchflow/internal/ipc"
)

var (
	jsonOutput bool

	statusCmd = &cobra.Command{
		Use:   "status",
		Short: "Exibe o estado de integridade e métricas do daemon em tempo real",
		Long:  `Consulta o daemon via Unix socket e exibe uma tabela detalhada com o estado dos repositórios vigiados, métricas de sincronização e fila de jobs.`,
		RunE:  runStatus,
	}
)

func init() {
	statusCmd.Flags().BoolVar(&jsonOutput, "json", false, "Exibe a resposta em formato JSON bruto")
	rootCmd.AddCommand(statusCmd)
}

func runStatus(cmd *cobra.Command, args []string) error {
	sockPath := resolveSocketPath()
	client := ipc.NewClient(sockPath)
	client.SetTimeout(3 * time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	status, err := client.Status(ctx)
	if err != nil {
		return fmt.Errorf("daemon inacessível: %w\nExecute 'watchflow start' para iniciar o serviço", err)
	}

	if jsonOutput {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(status)
	}

	renderStatusTable(status, sockPath)
	return nil
}

func renderStatusTable(s *ipc.StatusResponse, sockPath string) {
	fmt.Printf("\n=== WatchFlow Daemon ===\n")
	if s.Starting {
		fmt.Printf("Status:       INICIANDO (PID: %d) — alterações ainda não estão sendo capturadas\n", s.DaemonPID)
	} else {
		fmt.Printf("Status:       ATIVO (PID: %d)\n", s.DaemonPID)
	}
	fmt.Printf("Versão:       %s\n", s.Version)
	fmt.Printf("Tempo Ativo:  %s\n", s.Uptime)
	fmt.Printf("Socket IPC:   %s\n", sockPath)
	fmt.Printf("Fila de Jobs: %d pendentes | %d executando | %d bloqueados\n\n", s.PendingJobs, s.RunningJobs, s.BlockedJobs)

	if len(s.Watchers) == 0 {
		fmt.Println("Nenhum diretório monitorado configurado.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	_, _ = fmt.Fprintln(w, "REPOSITÓRIO\tSTATUS\tÚLTIMO EVENTO\tÚLTIMO SUCESSO\tÚLTIMO ERRO")
	_, _ = fmt.Fprintln(w, "-----------\t------\t-------------\t--------------\t-----------")

	for _, wt := range s.Watchers {
		lastEvent := wt.LastEventAt
		if lastEvent == "" {
			lastEvent = "-"
		}
		lastSuccess := wt.LastSuccessSyncAt
		if lastSuccess == "" {
			lastSuccess = "-"
		}
		lastErr := wt.LastError
		if lastErr == "" {
			lastErr = "-"
		}

		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", wt.Name, wt.Status, lastEvent, lastSuccess, lastErr)
	}

	_ = w.Flush()
	fmt.Println()

	// A tabela mostra o último erro, mas não se ele é um tropeço isolado ou um
	// sync parado há dias (issue #6). Isto fica embaixo, uma linha por watcher.
	var warned bool
	for _, wt := range s.Watchers {
		if msg := failureSummary(wt); msg != "" {
			fmt.Println(msg)
			warned = true
		}
	}
	if warned {
		fmt.Println()
	}
}

// failureSummary descreve uma sequência de falhas de sync ou um sync parcial,
// ou devolve "" quando o último sync do watcher deu certo por inteiro.
func failureSummary(wt ipc.WatcherStatusDTO) string {
	n := wt.ConsecutiveFailures
	if n == 0 {
		// Sync parcial (issue #7): o último sync foi, mas deixou algo para
		// trás. Não há sequência de falhas, então o aviso é outro.
		if wt.Status == "DEGRADED" && wt.LastError != "" {
			return fmt.Sprintf("⚠ %s: sincronizando, mas com pendência: %s", wt.Name, wt.LastError)
		}
		return ""
	}

	seq := "1 sync falhou"
	if n > 1 {
		seq = fmt.Sprintf("%d syncs falharam em sequência", n)
	}

	since := "nenhum sync bem-sucedido registrado"
	if wt.NoSuccessFor != "" {
		since = "último sucesso há " + wt.NoSuccessFor
	}

	return fmt.Sprintf("⚠ %s: %s; %s. Detalhes: watchflow logs --watcher %s", wt.Name, seq, since, wt.Name)
}
