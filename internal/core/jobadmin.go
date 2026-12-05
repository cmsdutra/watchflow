package core

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/watchflow/watchflow/internal/ipc"
	"github.com/watchflow/watchflow/internal/queue"
)

// minPruneAge impede um 'prune' que apague o histórico de agora há pouco. O
// histórico recente é o que se consulta ao investigar um problema em curso.
const minPruneAge = time.Hour

// DiscardJobs responde a 'watchflow jobs discard' (issue #5).
func (c *Coordinator) DiscardJobs(_ context.Context, req ipc.JobsActionRequest) (*ipc.JobsActionResponse, error) {
	return c.adminJobs(req, "descartados", queue.CanDiscard,
		"só jobs BLOCKED ou PENDING podem ser descartados",
		func(ids []string) (int64, error) { return c.store.DiscardJobs(ids, req.Reason) })
}

// RetryJobs responde a 'watchflow jobs retry' (issue #5).
func (c *Coordinator) RetryJobs(_ context.Context, req ipc.JobsActionRequest) (*ipc.JobsActionResponse, error) {
	return c.adminJobs(req, "devolvidos à fila", queue.CanRetry,
		"só jobs BLOCKED ou FAILED podem voltar para a fila",
		c.store.RetryJobs)
}

// adminJobs é o percurso comum de discard e retry: seleciona, separa o que o
// estado atual permite alterar, e aplica (ou só relata, em dry-run).
func (c *Coordinator) adminJobs(
	req ipc.JobsActionRequest,
	verb string,
	allowed func(queue.JobStatus) bool,
	notAllowed string,
	apply func([]string) (int64, error),
) (*ipc.JobsActionResponse, error) {
	if req.WatcherName != "" && !c.hasWatcher(req.WatcherName) {
		return nil, fmt.Errorf("watcher '%s' não existe na configuração", req.WatcherName)
	}
	status := queue.JobStatus(strings.ToUpper(req.Status))
	switch status {
	case "", queue.StatusPending, queue.StatusRunning, queue.StatusCompleted, queue.StatusFailed, queue.StatusBlocked:
	default:
		return nil, fmt.Errorf("status '%s' desconhecido; use PENDING, RUNNING, COMPLETED, FAILED ou BLOCKED", req.Status)
	}

	jobs, err := c.store.SelectJobs(queue.JobSelector{IDs: req.IDs, Status: status, WatcherID: req.WatcherName})
	if err != nil {
		return nil, err
	}

	res := &ipc.JobsActionResponse{DryRun: req.DryRun, Affected: []ipc.JobDTO{}}
	found := make(map[string]bool, len(jobs))
	var ids []string
	for _, j := range jobs {
		found[j.ID] = true
		if !allowed(j.Status) {
			res.Skipped = append(res.Skipped, ipc.SkippedJobDTO{ID: j.ID, Status: string(j.Status), Reason: notAllowed})
			continue
		}
		ids = append(ids, j.ID)
		res.Affected = append(res.Affected, jobToDTO(j))
	}
	for _, id := range req.IDs {
		if !found[id] {
			res.NotFound = append(res.NotFound, id)
		}
	}

	if req.DryRun || len(ids) == 0 {
		res.Message = fmt.Sprintf("%d job(s) seriam %s", len(ids), verb)
		if !req.DryRun {
			res.Message = "nenhum job a alterar"
		}
		return res, nil
	}

	n, err := apply(ids)
	if err != nil {
		return nil, err
	}
	// Entre a seleção e a escrita um worker pode ter pego ou concluído algum
	// job; a escrita filtra pelo estado de novo, e o número real é o dela.
	if int(n) != len(ids) {
		c.log.Info("parte dos jobs mudou de estado durante a operação",
			slog.Int("selecionados", len(ids)), slog.Int64("alterados", n))
	}
	c.log.Info("fila administrada manualmente", slog.String("acao", verb), slog.Int64("jobs", n))
	res.Message = fmt.Sprintf("%d job(s) %s", n, verb)
	return res, nil
}

// PruneJobs responde a 'watchflow jobs prune' (issue #5): remove o histórico
// terminal mais antigo que o pedido e compacta o banco, que de outro modo não
// encolhe. A retenção automática já roda; isto é para encurtá-la sob demanda e
// devolver o espaço ao disco.
func (c *Coordinator) PruneJobs(_ context.Context, req ipc.PruneRequest) (*ipc.PruneResponse, error) {
	age := time.Duration(req.OlderThanSeconds) * time.Second
	if age < minPruneAge {
		return nil, fmt.Errorf("idade mínima para prune é %s; o histórico recente é o que se usa para investigar uma falha", minPruneAge)
	}

	if req.DryRun {
		p, err := c.store.PreviewPurge(age)
		if err != nil {
			return nil, err
		}
		return &ipc.PruneResponse{
			DryRun:  true,
			Jobs:    p.Jobs,
			Runs:    p.Runs,
			Message: fmt.Sprintf("seriam removidos %d job(s) e %d execução(ões) com mais de %s", p.Jobs, p.Runs, age),
		}, nil
	}

	p, err := c.store.PurgeOldRecords(age)
	if err != nil {
		return nil, err
	}
	before, after, err := c.store.Compact()
	if err != nil {
		// O histórico já saiu; falhar a compactação só adia a devolução do
		// espaço. Relata sem desfazer nada.
		c.log.Warn("histórico removido, mas a compactação falhou", slog.Any("error", err))
		return &ipc.PruneResponse{
			Jobs: p.Jobs, Runs: p.Runs,
			Message: fmt.Sprintf("removidos %d job(s) e %d execução(ões); a compactação falhou: %v", p.Jobs, p.Runs, err),
		}, nil
	}

	c.log.Info("prune manual concluído",
		slog.Int64("jobs", p.Jobs), slog.Int64("execucoes", p.Runs),
		slog.Int64("bytes_antes", before), slog.Int64("bytes_depois", after))
	return &ipc.PruneResponse{
		Jobs: p.Jobs, Runs: p.Runs, BytesBefore: before, BytesAfter: after,
		Message: fmt.Sprintf("removidos %d job(s) e %d execução(ões)", p.Jobs, p.Runs),
	}, nil
}
