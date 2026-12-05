package queue

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Administração manual da fila (issue #5). Antes, a única forma de tirar da
// fila um job BLOCKED cujo conflito já tinha sido resolvido era editar o
// state.db à mão com o daemon rodando. Estas operações rodam dentro do daemon
// (via IPC), no mesmo banco e no mesmo pool de conexões dos workers.

// JobSelector escolhe jobs por ID, por status e por watcher. Os critérios
// informados se combinam (E). Ao menos IDs ou Status é obrigatório: um seletor
// vazio casaria com a fila inteira.
type JobSelector struct {
	IDs       []string
	Status    JobStatus
	WatcherID string
}

// CanDiscard diz se um job neste estado pode ser descartado. RUNNING pertence
// a um worker; COMPLETED e FAILED já terminaram.
func CanDiscard(s JobStatus) bool {
	return s == StatusBlocked || s == StatusPending
}

// CanRetry diz se um job neste estado pode voltar para a fila.
func CanRetry(s JobStatus) bool {
	return s == StatusBlocked || s == StatusFailed
}

// SelectJobs lista os jobs que casam com o seletor, do mais antigo ao mais
// recente.
func (s *Store) SelectJobs(sel JobSelector) ([]*Job, error) {
	if len(sel.IDs) == 0 && sel.Status == "" {
		return nil, fmt.Errorf("informe IDs de jobs ou um status; sem filtro a operação valeria para a fila inteira")
	}

	var (
		where []string
		args  []any
	)
	if len(sel.IDs) > 0 {
		where = append(where, "id IN ("+placeholders(len(sel.IDs))+")")
		for _, id := range sel.IDs {
			args = append(args, id)
		}
	}
	if sel.Status != "" {
		where = append(where, "status = ?")
		args = append(args, sel.Status)
	}
	if sel.WatcherID != "" {
		where = append(where, "watcher_id = ?")
		args = append(args, sel.WatcherID)
	}

	rows, err := s.db.Query(`
	SELECT id, watcher_id, pipeline_name, status, payload_files, retry_count, max_retries,
	       scheduled_for, COALESCE(last_error, ''), created_at, updated_at
	FROM jobs
	WHERE `+strings.Join(where, " AND ")+`
	ORDER BY created_at ASC;`, args...)
	if err != nil {
		return nil, fmt.Errorf("falha ao selecionar jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var jobs []*Job
	for rows.Next() {
		var (
			j           Job
			payloadText string
		)
		if err := rows.Scan(
			&j.ID, &j.WatcherID, &j.PipelineName, &j.Status, &payloadText,
			&j.RetryCount, &j.MaxRetries, &j.ScheduledFor, &j.LastError,
			&j.CreatedAt, &j.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(payloadText), &j.PayloadFiles); err != nil {
			return nil, fmt.Errorf("falha ao deserializar arquivos do job '%s': %w", j.ID, err)
		}
		jobs = append(jobs, &j)
	}
	return jobs, rows.Err()
}

// DiscardJobs marca como FAILED os jobs informados que ainda estão BLOCKED ou
// PENDING, e devolve quantos foram alterados. Os demais são ignorados.
//
// Não apaga: o job continua no histórico, com o motivo original e o do
// descarte em last_error, e pipeline_runs.job_id segue apontando para ele. A
// retenção remove o job depois, como qualquer outro FAILED.
func (s *Store) DiscardJobs(ids []string, reason string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	note := "descartado manualmente"
	if reason != "" {
		note += ": " + reason
	}

	args := []any{note, note}
	for _, id := range ids {
		args = append(args, id)
	}
	res, err := s.db.Exec(`
	UPDATE jobs
	SET status = 'FAILED',
		last_error = CASE WHEN COALESCE(last_error, '') = '' THEN ? ELSE last_error || ' | ' || ? END,
		locked_by = NULL, locked_at = NULL,
		updated_at = CURRENT_TIMESTAMP
	WHERE status IN ('BLOCKED', 'PENDING') AND id IN (`+placeholders(len(ids))+`);`, args...)
	if err != nil {
		return 0, fmt.Errorf("falha ao descartar jobs: %w", err)
	}
	return res.RowsAffected()
}

// RetryJobs devolve para PENDING, agendados para já e com as tentativas
// zeradas, os jobs informados que estão BLOCKED ou FAILED. Devolve quantos
// foram alterados.
//
// Um job de watcher ainda em CONFLICT_HALTED volta para a fila, mas o
// coordenador o segura até o 'resume', como faz com qualquer job desse watcher.
func (s *Store) RetryJobs(ids []string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	args := []any{time.Now()}
	for _, id := range ids {
		args = append(args, id)
	}
	res, err := s.db.Exec(`
	UPDATE jobs
	SET status = 'PENDING', retry_count = 0, scheduled_for = ?,
		locked_by = NULL, locked_at = NULL,
		updated_at = CURRENT_TIMESTAMP
	WHERE status IN ('BLOCKED', 'FAILED') AND id IN (`+placeholders(len(ids))+`);`, args...)
	if err != nil {
		return 0, fmt.Errorf("falha ao devolver jobs à fila: %w", err)
	}
	return res.RowsAffected()
}

// PreviewPurge conta o que PurgeOldRecords removeria com a mesma retenção, sem
// remover nada.
func (s *Store) PreviewPurge(retention time.Duration) (*PurgeResult, error) {
	if retention <= 0 {
		retention = DefaultRetention
	}
	cutoff := fmt.Sprintf("-%d seconds", int64(retention.Seconds()))

	res := &PurgeResult{}
	// Mesmos critérios de PurgeOldRecords: execuções antigas, mais as que
	// pertencem a jobs que vão sair (sem contar duas vezes).
	err := s.db.QueryRow(`
	SELECT COUNT(*) FROM pipeline_runs
	WHERE created_at < datetime('now', ?1)
	   OR job_id IN (
		SELECT id FROM jobs
		WHERE status IN ('COMPLETED', 'FAILED') AND updated_at < datetime('now', ?1)
	   );`, cutoff).Scan(&res.Runs)
	if err != nil {
		return nil, fmt.Errorf("falha ao contar execuções antigas: %w", err)
	}
	err = s.db.QueryRow(`
	SELECT COUNT(*) FROM jobs
	WHERE status IN ('COMPLETED', 'FAILED') AND updated_at < datetime('now', ?);`, cutoff).Scan(&res.Jobs)
	if err != nil {
		return nil, fmt.Errorf("falha ao contar jobs antigos: %w", err)
	}
	return res, nil
}

// Compact devolve ao sistema de arquivos o espaço das linhas já removidas e
// informa o tamanho do banco antes e depois, em bytes.
//
// O SQLite não encolhe o arquivo ao apagar: as páginas liberadas ficam
// reservadas para reuso. Num cofre real, 8,5 dos 11,7 MB do state.db eram
// páginas livres, mesmo com a retenção automática em dia. VACUUM reescreve o
// banco; com WAL, o checkpoint TRUNCATE em seguida zera o arquivo -wal.
func (s *Store) Compact() (before, after int64, err error) {
	size := func() (int64, error) {
		var pages, pageSize int64
		if err := s.db.QueryRow(`PRAGMA page_count;`).Scan(&pages); err != nil {
			return 0, err
		}
		if err := s.db.QueryRow(`PRAGMA page_size;`).Scan(&pageSize); err != nil {
			return 0, err
		}
		return pages * pageSize, nil
	}

	if before, err = size(); err != nil {
		return 0, 0, fmt.Errorf("falha ao medir o banco: %w", err)
	}
	if _, err = s.db.Exec(`VACUUM;`); err != nil {
		return 0, 0, fmt.Errorf("falha ao compactar o banco: %w", err)
	}
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	if after, err = size(); err != nil {
		return 0, 0, fmt.Errorf("falha ao medir o banco: %w", err)
	}
	return before, after, nil
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
