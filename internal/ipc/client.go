package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"time"
)

// ErrNoResponse indica que o daemon aceitou a conexão mas não respondeu dentro
// do prazo — sintoma de um daemon vivo porém travado, distinto de um daemon
// ausente (falha no dial).
var ErrNoResponse = errors.New("daemon não respondeu")

// Client provê acesso ergonômico aos serviços IPC do daemon do WatchFlow.
type Client struct {
	socketPath string
	timeout    time.Duration
	reqID      uint64
}

// NewClient inicializa um cliente configurado para o caminho do socket Unix.
func NewClient(socketPath string) *Client {
	return &Client{
		socketPath: socketPath,
		timeout:    5 * time.Second,
	}
}

// SetTimeout ajusta o tempo limite padrão para chamadas RPC.
func (c *Client) SetTimeout(t time.Duration) {
	if t > 0 {
		c.timeout = t
	}
}

// IsDaemonRunning verifica de forma não bloqueante se o daemon está ativo e respondendo.
func (c *Client) IsDaemonRunning() bool {
	conn, err := net.DialTimeout("unix", c.socketPath, 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// Call envia uma requisição JSON-RPC 2.0 e decodifica o resultado.
func (c *Client) Call(ctx context.Context, method string, params interface{}, result interface{}) error {
	// Mesmo limite de sun_path do servidor: sem esta checagem o dial devolve
	// 'invalid argument', que manda o usuário procurar um daemon caído quando o
	// problema é só o tamanho do caminho configurado.
	if len(c.socketPath) >= maxSocketPathLen {
		return fmt.Errorf(
			"caminho do socket Unix tem %d bytes e excede o limite de %d imposto pelo sistema operacional: '%s'; "+
				"configure 'daemon.socket_path' para um diretório mais curto",
			len(c.socketPath), maxSocketPathLen-1, c.socketPath)
	}

	dialer := net.Dialer{Timeout: c.timeout}
	conn, err := dialer.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return fmt.Errorf("não foi possível conectar ao daemon do WatchFlow em '%s': %w (o daemon está em execução?)", c.socketPath, err)
	}
	defer func() { _ = conn.Close() }()

	// O timeout do dialer só cobre a conexão. Sem um prazo na conversa, um
	// daemon que aceita a conexão mas não responde (handler travado) pendura o
	// cliente para sempre — foi o que fez 'pause' e 'status' congelarem as
	// sessões em vez de falharem. Vale o mais curto entre c.timeout e o ctx.
	deadline := time.Now().Add(c.timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	budget := time.Until(deadline).Round(100 * time.Millisecond)
	if err := conn.SetDeadline(deadline); err != nil {
		return fmt.Errorf("falha ao definir prazo da chamada IPC: %w", err)
	}
	// Cancelamento do ctx também interrompe a espera.
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	var paramsRaw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("falha ao serializar parâmetros: %w", err)
		}
		paramsRaw = b
	}

	reqID := atomic.AddUint64(&c.reqID, 1)
	req := Request{
		JSONRPC: "2.0",
		ID:      reqID,
		Method:  method,
		Params:  paramsRaw,
	}

	enc := json.NewEncoder(conn)
	if err := enc.Encode(req); err != nil {
		return fmt.Errorf("falha ao enviar requisição IPC: %w", err)
	}

	dec := json.NewDecoder(conn)
	var resp Response
	if err := dec.Decode(&resp); err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return fmt.Errorf("%w: método '%s' sem resposta em %s; o daemon aceitou a conexão mas não respondeu "+
				"(pode estar travado — verifique com 'watchflow doctor')",
				ErrNoResponse, method, budget)
		}
		return fmt.Errorf("falha ao ler resposta do daemon: %w", err)
	}

	if resp.Error != nil {
		return fmt.Errorf("erro retornado pelo daemon (código %d): %s", resp.Error.Code, resp.Error.Message)
	}

	if result != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, result); err != nil {
			return fmt.Errorf("falha ao desserializar resultado: %w", err)
		}
	}

	return nil
}

// Status consulta o estado detalhado do daemon e métricas de todos os watchers.
func (c *Client) Status(ctx context.Context) (*StatusResponse, error) {
	var resp StatusResponse
	if err := c.Call(ctx, "status", nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Jobs consulta o estado da fila persistente do daemon.
func (c *Client) Jobs(ctx context.Context, watcherName string, limit int) (*JobsResponse, error) {
	var res JobsResponse
	if err := c.Call(ctx, "jobs", ListRequest{WatcherName: watcherName, Limit: limit}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Runs consulta o histórico de auditoria de execuções de pipeline.
func (c *Client) Runs(ctx context.Context, watcherName string, limit int) (*RunsResponse, error) {
	var res RunsResponse
	if err := c.Call(ctx, "runs", ListRequest{WatcherName: watcherName, Limit: limit}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Reload solicita que o daemon releia o arquivo de configuração.
func (c *Client) Reload(ctx context.Context) (*ReloadResponse, error) {
	var res ReloadResponse
	if err := c.Call(ctx, "reload", nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Sync solicita a sincronização imediata de um watcher ou de todos se watcherName for vazio.
func (c *Client) Sync(ctx context.Context, watcherName string) (*SyncResponse, error) {
	var resp SyncResponse
	req := SyncRequest{WatcherName: watcherName}
	if err := c.Call(ctx, "sync", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Pause pausa o monitoramento e execução de pipelines de um watcher.
func (c *Client) Pause(ctx context.Context, watcherName string) (*ActionResponse, error) {
	var resp ActionResponse
	req := ActionRequest{WatcherName: watcherName}
	if err := c.Call(ctx, "pause", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Resume retoma a operação regular de um watcher pausado ou halted.
func (c *Client) Resume(ctx context.Context, watcherName string) (*ActionResponse, error) {
	var resp ActionResponse
	req := ActionRequest{WatcherName: watcherName}
	if err := c.Call(ctx, "resume", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// DiscardJobs descarta (marca como FAILED) os jobs selecionados que estão
// BLOCKED ou PENDING.
func (c *Client) DiscardJobs(ctx context.Context, req JobsActionRequest) (*JobsActionResponse, error) {
	var resp JobsActionResponse
	if err := c.Call(ctx, "jobs.discard", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// RetryJobs devolve para a fila os jobs selecionados que estão BLOCKED ou FAILED.
func (c *Client) RetryJobs(ctx context.Context, req JobsActionRequest) (*JobsActionResponse, error) {
	var resp JobsActionResponse
	if err := c.Call(ctx, "jobs.retry", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// PruneJobs remove o histórico terminal antigo e compacta o banco.
func (c *Client) PruneJobs(ctx context.Context, req PruneRequest) (*PruneResponse, error) {
	var resp PruneResponse
	if err := c.Call(ctx, "jobs.prune", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Stop solicita o desligamento ordenado (graceful shutdown) do daemon.
func (c *Client) Stop(ctx context.Context) (*ActionResponse, error) {
	var resp ActionResponse
	if err := c.Call(ctx, "stop", nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}
