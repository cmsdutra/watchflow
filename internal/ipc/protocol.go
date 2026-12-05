package ipc

import (
	"encoding/json"
)

// Request representa uma mensagem JSON-RPC 2.0 enviada pelo cliente.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response representa a resposta JSON-RPC 2.0 enviada pelo servidor.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError detalha erros ocorridos durante o processamento da chamada RPC.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// StatusResponse consolida as métricas e estado do daemon para 'watchflow status'.
type StatusResponse struct {
	DaemonPID   int                `json:"daemon_pid"`
	Uptime      string             `json:"uptime"`
	Version     string             `json:"version"`
	Watchers    []WatcherStatusDTO `json:"watchers"`
	PendingJobs int                `json:"pending_jobs"`
	RunningJobs int                `json:"running_jobs"`
	BlockedJobs int                `json:"blocked_jobs"`
	// Starting é true enquanto o boot não registrou todos os watchers. Com
	// omitempty, um daemon anterior a este campo continua lido como pronto.
	Starting bool `json:"starting,omitempty"`
}

// WatcherStatusDTO reflete o estado operacional de um watcher para exibição na CLI.
type WatcherStatusDTO struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Path              string `json:"path"`
	Status            string `json:"status"`
	LastEventAt       string `json:"last_event_at,omitempty"`
	LastSuccessSyncAt string `json:"last_success_sync_at,omitempty"`
	LastFailedSyncAt  string `json:"last_failed_sync_at,omitempty"`
	LastError         string `json:"last_error,omitempty"`
	// ConsecutiveFailures conta os syncs que falharam desde o último sucesso.
	ConsecutiveFailures int `json:"consecutive_failures,omitempty"`
	// NoSuccessFor diz há quanto tempo não há sync bem-sucedido (ex.: "1d 22h").
	// Só vem preenchido quando há falhas em sequência e já houve algum sucesso.
	NoSuccessFor string `json:"no_success_for,omitempty"`
}

// SyncRequest parâmetros para o comando sync.
type SyncRequest struct {
	WatcherName string `json:"watcher_name,omitempty"`
}

// SyncResponse resultado da solicitação de sincronização imediata.
type SyncResponse struct {
	EnqueuedJobs []string `json:"enqueued_jobs"`
	Message      string   `json:"message"`
}

// ListRequest parâmetros de consulta paginada para 'jobs' e 'runs'.
type ListRequest struct {
	WatcherName string `json:"watcher_name,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// JobsResponse devolve o estado da fila persistente.
type JobsResponse struct {
	Jobs []JobDTO `json:"jobs"`
}

// JobDTO representa uma entrada da fila SQLite para exibição.
type JobDTO struct {
	ID           string `json:"id"`
	WatcherID    string `json:"watcher_id"`
	PipelineName string `json:"pipeline_name"`
	Status       string `json:"status"`
	Files        int    `json:"files"`
	RetryCount   int    `json:"retry_count"`
	MaxRetries   int    `json:"max_retries"`
	ScheduledFor string `json:"scheduled_for,omitempty"`
	LastError    string `json:"last_error,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
}

// RunsResponse devolve o histórico de auditoria de execuções.
type RunsResponse struct {
	Runs []RunDTO `json:"runs"`
}

// RunDTO representa uma execução registrada em pipeline_runs.
type RunDTO struct {
	ID           string `json:"id"`
	JobID        string `json:"job_id,omitempty"`
	WatcherID    string `json:"watcher_id"`
	PipelineName string `json:"pipeline_name"`
	Status       string `json:"status"`
	DurationMs   int64  `json:"duration_ms"`
	ErrorStep    string `json:"error_step,omitempty"`
	ErrorDetails string `json:"error_details,omitempty"`
	CreatedAt    string `json:"created_at"`
}

// ReloadResponse relata o resultado de uma recarga de configuração.
type ReloadResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`

	WatchersAdded   []string `json:"watchers_added,omitempty"`
	WatchersRemoved []string `json:"watchers_removed,omitempty"`
	WatchersUpdated []string `json:"watchers_updated,omitempty"`
	PipelinesTotal  int      `json:"pipelines_total"`

	// NeedsRestart lista as mudanças que não podem ser aplicadas com o daemon
	// no ar (a seção 'daemon'), para que o usuário saiba que precisa reiniciar.
	NeedsRestart []string `json:"needs_restart,omitempty"`

	// Warnings repassa os avisos da configuração (ex.: repositório sem remote).
	Warnings []string `json:"warnings,omitempty"`
}

// ActionRequest parâmetros para comandos como pause e resume.
type ActionRequest struct {
	WatcherName string `json:"watcher_name,omitempty"`
}

// ActionResponse resultado de comandos operacionais (pause, resume, stop).
type ActionResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}
