package core_test

import (
	"testing"
	"time"

	"github.com/watchflow/watchflow/internal/config"
	"github.com/watchflow/watchflow/internal/ipc"
	"github.com/watchflow/watchflow/internal/providers"
)

// Issue #5, com o daemon rodando: um conflito real deixa um job BLOCKED, e
// discard/retry o tiram de lá pelo coordenador, refletindo no 'status' na hora.
func TestJobsAdminWithRunningDaemon(t *testing.T) {
	action := &conflictAction{name: "test.jobadmin.conflict"}
	if err := providers.DefaultRegistry.Register(action); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { providers.DefaultRegistry.Unregister(action.Name()) })

	cfg, _ := newTestConfig(t, "pipe", []config.Step{{Action: action.Name()}})
	coord, ctx := startCoordinator(t, cfg)

	if _, err := coord.Sync(ctx, "vault"); err != nil {
		t.Fatal(err)
	}
	blocked := func() int {
		t.Helper()
		st, err := coord.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return st.BlockedJobs
	}
	deadline := time.Now().Add(10 * time.Second)
	for blocked() != 1 {
		if time.Now().After(deadline) {
			t.Fatal("o conflito não deixou um job BLOCKED a tempo")
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Prévia: mostra o job, não altera nada.
	sel := ipc.JobsActionRequest{Status: "blocked", WatcherName: "vault", DryRun: true}
	preview, err := coord.DiscardJobs(ctx, sel)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Affected) != 1 || blocked() != 1 {
		t.Fatalf("prévia deveria listar 1 job sem alterá-lo: %+v (bloqueados: %d)", preview, blocked())
	}
	id := preview.Affected[0].ID

	// Retry: volta para a fila (o watcher segue em conflito, então o
	// coordenador só o segura), e deixa de contar como bloqueado.
	retried, err := coord.RetryJobs(ctx, ipc.JobsActionRequest{IDs: []string{id}})
	if err != nil || len(retried.Affected) != 1 {
		t.Fatalf("retry: %+v, %v", retried, err)
	}
	if n := blocked(); n != 0 {
		t.Errorf("após retry, bloqueados = %d", n)
	}

	// Discard do mesmo job, agora PENDING, com um ID inexistente junto.
	discarded, err := coord.DiscardJobs(ctx, ipc.JobsActionRequest{IDs: []string{id, "nao-existe"}, Reason: "teste"})
	if err != nil {
		t.Fatal(err)
	}
	if len(discarded.Affected) != 1 || len(discarded.NotFound) != 1 || discarded.NotFound[0] != "nao-existe" {
		t.Errorf("discard: %+v", discarded)
	}

	jobs, err := coord.Jobs(ctx, "vault", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs.Jobs {
		if j.ID == id && j.Status != "FAILED" {
			t.Errorf("job descartado deveria estar FAILED: %+v", j)
		}
	}

	// Seletor vazio e status inventado são recusados.
	if _, err := coord.DiscardJobs(ctx, ipc.JobsActionRequest{}); err == nil {
		t.Error("seletor vazio deveria ser recusado")
	}
	if _, err := coord.RetryJobs(ctx, ipc.JobsActionRequest{Status: "QUEBRADO"}); err == nil {
		t.Error("status desconhecido deveria ser recusado")
	}
}

func TestPruneRejectsRecentHistory(t *testing.T) {
	cfg, _ := newTestConfig(t, "pipe", []config.Step{})
	coord, ctx := startCoordinator(t, cfg)

	if _, err := coord.PruneJobs(ctx, ipc.PruneRequest{OlderThanSeconds: 60}); err == nil {
		t.Error("prune de histórico com menos de 1h deveria ser recusado")
	}
	res, err := coord.PruneJobs(ctx, ipc.PruneRequest{OlderThanSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	if res.BytesBefore == 0 {
		t.Errorf("prune real deveria relatar o tamanho do banco: %+v", res)
	}
}
