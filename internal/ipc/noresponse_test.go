package ipc_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/watchflow/watchflow/internal/ipc"
)

// Um daemon que aceita a conexão mas nunca responde (handler travado) pendurava
// 'pause' e 'status' para sempre: o timeout do cliente só cobria o dial.
func TestClientFailsWhenDaemonAcceptsButNeverResponds(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "wf.sock")
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()

	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			// Lê a requisição e não responde nunca, como o daemon travado.
			go func(c net.Conn) {
				buf := make([]byte, 4096)
				for {
					if _, err := c.Read(buf); err != nil {
						return
					}
				}
			}(conn)
		}
	}()

	client := ipc.NewClient(sockPath)
	client.SetTimeout(500 * time.Millisecond)

	start := time.Now()
	_, err = client.Status(context.Background())
	elapsed := time.Since(start)

	if !errors.Is(err, ipc.ErrNoResponse) {
		t.Fatalf("esperava ErrNoResponse, obteve %v", err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("cliente demorou %s para desistir; o prazo era 500ms", elapsed)
	}
}

// O prazo do ctx, quando mais curto, prevalece sobre o timeout do cliente.
func TestClientHonorsShorterContextDeadline(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "wf.sock")
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		// Aceita e segura as conexões abertas, sem nunca responder.
		var held []net.Conn
		defer func() {
			for _, c := range held {
				_ = c.Close()
			}
		}()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			held = append(held, c)
		}
	}()

	client := ipc.NewClient(sockPath)
	client.SetTimeout(30 * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	if _, err := client.Pause(ctx, "w"); err == nil {
		t.Fatal("esperava erro de prazo")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("o prazo de 300ms do ctx foi ignorado (levou %s)", elapsed)
	}
}

func TestPIDFileRoundTrip(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "wf.sock")

	if _, err := ipc.ReadPIDFile(sockPath); err == nil {
		t.Fatal("ler PID inexistente deveria falhar")
	}
	if err := ipc.WritePIDFile(sockPath); err != nil {
		t.Fatal(err)
	}
	pid, err := ipc.ReadPIDFile(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	if pid != os.Getpid() {
		t.Errorf("PID lido = %d, esperado %d", pid, os.Getpid())
	}

	// Só remove o arquivo se ele pertencer ao processo corrente.
	if err := os.WriteFile(ipc.PIDFilePath(sockPath), []byte("999999"), 0o600); err != nil {
		t.Fatal(err)
	}
	ipc.RemovePIDFile(sockPath)
	if _, err := os.Stat(ipc.PIDFilePath(sockPath)); err != nil {
		t.Error("arquivo de PID de outro processo não deveria ser apagado")
	}
}
