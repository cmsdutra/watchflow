package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	xterm "github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
	"github.com/watchflow/watchflow/internal/ipc"
)

// Administração da fila pela CLI (issue #5). Tudo passa pelo daemon: escrever
// direto no state.db concorreria com os workers.

var (
	adminStatus  string
	adminWatcher string
	adminReason  string
	adminDryRun  bool
	adminYes     bool
	pruneOlder   string
)

var jobsDiscardCmd = &cobra.Command{
	Use:   "discard [id...]",
	Short: "Descarta jobs BLOCKED ou PENDING (marca como FAILED, preservando o histórico)",
	Long: `Tira da fila jobs que não devem mais rodar, por exemplo os que ficaram
BLOCKED por um conflito já resolvido. O job não é apagado: vira FAILED, com o
motivo original e o do descarte registrados, e sai do contador de bloqueados.

Mostra o que será afetado e pede confirmação; --yes pula a pergunta.`,
	Example: `  watchflow jobs discard --status BLOCKED
  watchflow jobs discard job_1788000000001_vault_sync --reason "conflito resolvido à mão"
  watchflow jobs discard --status BLOCKED --watcher meu-vault --dry-run`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runJobsAdmin(cmd, args, "descartar", (*ipc.Client).DiscardJobs)
	},
}

var jobsRetryCmd = &cobra.Command{
	Use:   "retry [id...]",
	Short: "Devolve jobs BLOCKED ou FAILED para a fila, com as tentativas zeradas",
	Long: `Reagenda para já os jobs selecionados. Um job de watcher ainda em
CONFLICT_HALTED volta para a fila, mas só roda depois de 'watchflow resume'.`,
	Example: `  watchflow jobs retry job_1788000000002_vault_sync
  watchflow jobs retry --status FAILED --watcher meu-vault`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runJobsAdmin(cmd, args, "devolver à fila", (*ipc.Client).RetryJobs)
	},
}

var jobsPruneCmd = &cobra.Command{
	Use:   "prune",
	Short: "Remove jobs COMPLETED/FAILED e execuções antigos e compacta o banco",
	Long: `A retenção automática já remove o histórico com mais de 7 dias, mas o
SQLite não devolve ao disco o espaço liberado. O prune remove o histórico mais
antigo que --older-than e em seguida compacta o state.db.

Jobs PENDING, RUNNING e BLOCKED nunca são removidos.`,
	Example: `  watchflow jobs prune --older-than 30d --dry-run
  watchflow jobs prune --older-than 3d --yes`,
	RunE: runJobsPrune,
}

func init() {
	for _, c := range []*cobra.Command{jobsDiscardCmd, jobsRetryCmd} {
		c.Flags().StringVar(&adminStatus, "status", "", "Seleciona por status (ex.: BLOCKED, FAILED)")
		c.Flags().StringVar(&adminWatcher, "watcher", "", "Restringe a um watcher")
		c.Flags().BoolVar(&adminDryRun, "dry-run", false, "Só mostra o que seria afetado")
		c.Flags().BoolVarP(&adminYes, "yes", "y", false, "Não pede confirmação")
	}
	jobsDiscardCmd.Flags().StringVar(&adminReason, "reason", "", "Motivo registrado no job descartado")

	jobsPruneCmd.Flags().StringVar(&pruneOlder, "older-than", "", "Idade mínima do histórico a remover (ex.: 30d, 12h)")
	jobsPruneCmd.Flags().BoolVar(&adminDryRun, "dry-run", false, "Só conta o que seria removido")
	jobsPruneCmd.Flags().BoolVarP(&adminYes, "yes", "y", false, "Não pede confirmação")
	_ = jobsPruneCmd.MarkFlagRequired("older-than")

	jobsCmd.AddCommand(jobsDiscardCmd, jobsRetryCmd, jobsPruneCmd)
}

type jobsAdminCall func(*ipc.Client, context.Context, ipc.JobsActionRequest) (*ipc.JobsActionResponse, error)

func runJobsAdmin(cmd *cobra.Command, ids []string, verb string, call jobsAdminCall) error {
	if len(ids) == 0 && adminStatus == "" {
		return fmt.Errorf("informe IDs de jobs ou --status; sem filtro a operação valeria para a fila inteira")
	}
	out := cmd.OutOrStdout()
	client := ipc.NewClient(resolveSocketPath())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	req := ipc.JobsActionRequest{
		IDs: ids, Status: strings.ToUpper(adminStatus), WatcherName: adminWatcher,
		Reason: adminReason, DryRun: true,
	}
	preview, err := call(client, ctx, req)
	if err != nil {
		return fmt.Errorf("falha ao consultar a fila: %w", err)
	}
	renderJobsAdminPreview(out, preview)

	if len(preview.Affected) == 0 {
		_, _ = fmt.Fprintln(out, "Nenhum job a alterar.")
		return nil
	}
	if adminDryRun {
		return nil
	}
	ok, err := confirm(cmd, fmt.Sprintf("%s %d job(s)?", capitalize(verb), len(preview.Affected)))
	if err != nil || !ok {
		if err == nil {
			_, _ = fmt.Fprintln(out, "Nada foi alterado.")
		}
		return err
	}

	// A execução leva exatamente os IDs que o usuário viu e confirmou. Com
	// --status, a seleção poderia ter mudado entre a prévia e a confirmação.
	req.IDs = make([]string, 0, len(preview.Affected))
	for _, j := range preview.Affected {
		req.IDs = append(req.IDs, j.ID)
	}
	req.Status, req.WatcherName, req.DryRun = "", "", false

	res, err := call(client, ctx, req)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "✔ %s\n", res.Message)
	return nil
}

func renderJobsAdminPreview(out io.Writer, r *ipc.JobsActionResponse) {
	if len(r.Affected) > 0 {
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "ID\tWATCHER\tSTATUS\tATUALIZADO\tÚLTIMO ERRO")
		for _, j := range r.Affected {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n",
				j.ID, j.WatcherID, j.Status, j.UpdatedAt, truncateCell(j.LastError, 50))
		}
		_ = w.Flush()
	}
	for _, s := range r.Skipped {
		_, _ = fmt.Fprintf(out, "  ignorado: %s (%s): %s\n", s.ID, s.Status, s.Reason)
	}
	for _, id := range r.NotFound {
		_, _ = fmt.Fprintf(out, "  não encontrado: %s\n", id)
	}
}

func runJobsPrune(cmd *cobra.Command, _ []string) error {
	age, err := parseAge(pruneOlder)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	client := ipc.NewClient(resolveSocketPath())
	// VACUUM reescreve o banco inteiro; num state.db grande leva segundos.
	client.SetTimeout(2 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	req := ipc.PruneRequest{OlderThanSeconds: int64(age.Seconds()), DryRun: true}
	preview, err := client.PruneJobs(ctx, req)
	if err != nil {
		return fmt.Errorf("falha ao consultar o histórico: %w", err)
	}
	_, _ = fmt.Fprintln(out, preview.Message)
	if adminDryRun {
		return nil
	}
	if ok, err := confirm(cmd, "Remover e compactar o banco?"); err != nil || !ok {
		if err == nil {
			_, _ = fmt.Fprintln(out, "Nada foi alterado.")
		}
		return err
	}

	req.DryRun = false
	res, err := client.PruneJobs(ctx, req)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "✔ %s\n", res.Message)
	if res.BytesBefore > 0 {
		_, _ = fmt.Fprintf(out, "  banco: %s → %s\n", humanBytes(res.BytesBefore), humanBytes(res.BytesAfter))
	}
	return nil
}

// parseAge aceita o que time.ParseDuration aceita e também dias ("30d"),
// que é a unidade natural para idade de histórico.
func parseAge(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, "d") {
		n, err := strconv.ParseFloat(strings.TrimSuffix(s, "d"), 64)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("idade inválida '%s'; use por exemplo 30d ou 12h", s)
		}
		return time.Duration(n * float64(24*time.Hour)), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("idade inválida '%s'; use por exemplo 30d ou 12h", s)
	}
	return d, nil
}

// confirm pergunta sim/não. Sem terminal interativo, recusa em vez de assumir:
// um script que esqueceu --yes não deve alterar a fila por acidente.
func confirm(cmd *cobra.Command, question string) (bool, error) {
	if adminYes {
		return true, nil
	}
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok {
		if !xterm.IsTerminal(f.Fd()) {
			return false, fmt.Errorf("sem terminal interativo para confirmar; use --yes")
		}
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s [s/N] ", question)
	line, _ := bufio.NewReader(in).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "s", "sim", "y", "yes":
		return true, nil
	}
	return false, nil
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
