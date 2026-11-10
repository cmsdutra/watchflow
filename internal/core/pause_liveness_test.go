package core_test

// Regressões do incidente de 2026-11-10 ("WatchFlow trava e não responde a
// pause e status"): o Pause segurava c.mu enquanto liberava os handles do
// watcher; quando a liberação travava, 'status', o pull periódico e o
// enfileiramento de lotes congelavam junto, para sempre.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/watchflow/watchflow/internal/config"
	"github.com/watchflow/watchflow/internal/core"
	"github.com/watchflow/watchflow/internal/providers"
	"github.com/watchflow/watchflow/internal/queue"
)

func startCoordinator(t *testing.T, cfg *config.Config) (*core.Coordinator, context.Context) {
	t.Helper()
	coord, err := core.NewCoordinator(cfg, "test")
	if err != nil {
		t.Fatalf("falha ao criar coordenador: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = coord.Start(ctx) }()
	t.Cleanup(func() {
		shutdownCtx, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		_ = coord.Shutdown(shutdownCtx)
		cancel()
	})

	deadline := time.Now().Add(10 * time.Second)
	for !coord.IsCapturing("vault") {
		if time.Now().After(deadline) {
			t.Fatal("watcher não ficou ativo a tempo")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return coord, ctx
}

func boundedCall(t *testing.T, limit time.Duration, what string, fn func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s falhou: %v", what, err)
		}
	case <-time.After(limit):
		t.Fatalf("DEADLOCK: %s não retornou em %s", what, limit)
	}
}

func TestPauseUnderChurnKeepsDaemonResponsive(t *testing.T) {
	cfg, _ := newTestConfig(t, "noop", []config.Step{})
	vault := cfg.Watchers[0].ResolvedPath
	for i := 0; i < 300; i++ {
		if err := os.MkdirAll(filepath.Join(vault, fmt.Sprintf("d%03d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	coord, ctx := startCoordinator(t, cfg)

	// Atividade concorrente equivalente ao git criando/apagando index.lock.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			p := filepath.Join(vault, fmt.Sprintf("d%03d", i%300), "index.lock")
			_ = os.WriteFile(p, []byte("x"), 0o644)
			_ = os.Remove(p)
		}
	}()
	defer func() { close(stop); wg.Wait() }()
	time.Sleep(300 * time.Millisecond)

	// 'status' em paralelo ao pause: nenhuma chamada pode ficar presa. A
	// goroutine só reporta; quem decide a falha é a goroutine do teste.
	statusDone := make(chan error, 1)
	var slowest time.Duration
	go func() {
		for i := 0; i < 20; i++ {
			start := time.Now()
			res := make(chan error, 1)
			go func() { _, err := coord.Status(ctx); res <- err }()
			select {
			case err := <-res:
				if err != nil {
					statusDone <- fmt.Errorf("Status falhou durante pause: %w", err)
					return
				}
			case <-time.After(5 * time.Second):
				statusDone <- fmt.Errorf("DEADLOCK: Status não retornou em 5s durante pause")
				return
			}
			if d := time.Since(start); d > slowest {
				slowest = d
			}
			time.Sleep(25 * time.Millisecond)
		}
		statusDone <- nil
	}()

	for round := 0; round < 3; round++ {
		boundedCall(t, 30*time.Second, "Pause sob atividade concorrente", func() error {
			_, err := coord.Pause(ctx, "vault")
			return err
		})
		boundedCall(t, 30*time.Second, "Resume sob atividade concorrente", func() error {
			_, err := coord.Resume(ctx, "vault")
			return err
		})
	}
	if err := <-statusDone; err != nil {
		t.Fatal(err)
	}
	t.Logf("Status mais lento durante pause/resume: %s", slowest)
}

// O job em voo no momento do pause não pode, ao terminar, apagar o PAUSED.
func TestPauseSurvivesInFlightJobSuccess(t *testing.T) {
	action := &slowAction{name: "test.slow.pausecl", duration: 800 * time.Millisecond}
	if err := providers.DefaultRegistry.Register(action); err != nil {
		t.Fatalf("falha ao registrar action de teste: %v", err)
	}
	t.Cleanup(func() { providers.DefaultRegistry.Unregister(action.Name()) })

	cfg, _ := newTestConfig(t, "slow-pipe", []config.Step{{Action: action.name}})
	coord, ctx := startCoordinator(t, cfg)

	if _, err := coord.Sync(ctx, "vault"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if started, _, _ := action.state(); started {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job não começou a tempo")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if _, err := coord.Pause(ctx, "vault"); err != nil {
		t.Fatal(err)
	}

	deadline = time.Now().Add(10 * time.Second)
	for {
		if _, finished, _ := action.state(); finished {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job não terminou a tempo")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond) // dá tempo ao runner de gravar o resultado

	rec, err := coord.Store().GetWatcher("vault")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != queue.WatcherPaused {
		t.Errorf("status persistido após o job em voo = %s; esperado PAUSED", rec.Status)
	}
}
