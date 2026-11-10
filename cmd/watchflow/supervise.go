package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/watchflow/watchflow/internal/ipc"
)

// livenessTimeout é o prazo para o daemon responder a 'status' no teste de
// vivacidade do supervisor. 'status' é uma leitura curta; um daemon saudável
// responde em milissegundos mesmo sob carga.
const livenessTimeout = 15 * time.Second

// handleActionTimeout é o prazo de 'pause' e 'resume'. Eles liberam/reabrem um
// handle por diretório vigiado, o que em cofres grandes leva alguns segundos;
// passado o prazo, o cliente falha com erro em vez de pendurar quem o chamou.
const handleActionTimeout = 30 * time.Second

// daemonExitWait é quanto o supervisor espera o processo travado sumir (e o
// socket deixar de aceitar conexões) depois de encerrá-lo.
const daemonExitWait = 10 * time.Second

// daemonState é o resultado do teste de vivacidade.
type daemonState int

const (
	daemonAbsent daemonState = iota
	daemonHealthy
	daemonHung
)

// probeDaemon distingue daemon ausente, saudável e vivo-porém-travado. Só o
// último exige intervenção: o processo existe e segura o socket, então
// '--detach' achava que estava tudo bem e o sync ficava parado indefinidamente.
func probeDaemon(client *ipc.Client) (daemonState, error) {
	if !client.IsDaemonRunning() {
		return daemonAbsent, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), livenessTimeout)
	defer cancel()
	client.SetTimeout(livenessTimeout)

	_, err := client.Status(ctx)
	switch {
	case err == nil:
		return daemonHealthy, nil
	case errors.Is(err, ipc.ErrNoResponse):
		return daemonHung, err
	default:
		// Outro erro (ex.: conexão recusada no meio do caminho, daemon
		// encerrando): não é evidência de trava; não mata nada.
		return daemonHealthy, err
	}
}

// restartHungDaemon encerra o daemon travado identificado pelo arquivo de PID.
// Recusa-se a agir sem confirmar que o PID pertence ao WatchFlow: um PID
// reciclado pelo sistema poderia ser qualquer outro programa do usuário.
func restartHungDaemon(sockPath string) error {
	pid, err := ipc.ReadPIDFile(sockPath)
	if err != nil {
		return fmt.Errorf("daemon travado, mas o PID dele é desconhecido (%v); encerre 'watchflow.exe' manualmente", err)
	}

	ok, err := isWatchflowProcess(pid)
	if err != nil {
		return fmt.Errorf("daemon travado, mas não foi possível verificar o processo %d: %w", pid, err)
	}
	if !ok {
		return fmt.Errorf("daemon travado, mas o PID %d registrado não é do WatchFlow; encerre 'watchflow.exe' manualmente", pid)
	}

	proc, err := os.FindProcess(pid)
	if err != nil {
		return fmt.Errorf("falha ao localizar o processo %d: %w", pid, err)
	}
	if err := proc.Kill(); err != nil {
		return fmt.Errorf("falha ao encerrar o daemon travado (PID %d): %w", pid, err)
	}

	// Espera o socket parar de aceitar conexões; o novo daemon remove o
	// arquivo órfão sozinho ao subir (ipc.Server.Start).
	client := ipc.NewClient(sockPath)
	deadline := time.Now().Add(daemonExitWait)
	for client.IsDaemonRunning() {
		if time.Now().After(deadline) {
			return fmt.Errorf("daemon travado (PID %d) encerrado, mas o socket continua respondendo após %s", pid, daemonExitWait)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}
