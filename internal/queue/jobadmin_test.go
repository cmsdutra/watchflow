package queue_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/watchflow/watchflow/internal/queue"
)

// seedAdminJobs cria um job em cada estado relevante para a administração da fila.
func seedAdminJobs(t *testing.T, store *queue.Store) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	enqueue := func(id string) {
		t.Helper()
		must(store.EnqueueJob(&queue.Job{ID: id, WatcherID: "w", PipelineName: "p", MaxRetries: 5}))
	}

	// O job em execução sai da fila antes de os outros existirem.
	enqueue("running")
	j, err := store.DequeueNextPending("worker")
	must(err)
	if j == nil || j.ID != "running" {
		t.Fatalf("esperava retirar 'running' da fila, obteve %+v", j)
	}

	for _, id := range []string{"pending", "completed", "failed", "blocked", "blocked2"} {
		enqueue(id)
	}
	must(store.MarkJobCompleted("completed"))
	must(store.MarkJobFailed("failed", "erro fatal", false, 0))
	must(store.MarkJobBlocked("blocked", "conflito de merge detectado"))
	must(store.MarkJobBlocked("blocked2", "conflito de merge detectado"))
}

func jobStatus(t *testing.T, store *queue.Store, id string) *queue.Job {
	t.Helper()
	jobs, err := store.SelectJobs(queue.JobSelector{IDs: []string{id}})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("job '%s' não encontrado: %v", id, err)
	}
	return jobs[0]
}

func TestSelectJobs(t *testing.T) {
	store := newStoreWithWatcher(t)
	seedAdminJobs(t, store)

	blocked, err := store.SelectJobs(queue.JobSelector{Status: queue.StatusBlocked})
	if err != nil || len(blocked) != 2 {
		t.Fatalf("esperava 2 BLOCKED, obteve %d (%v)", len(blocked), err)
	}

	both, _ := store.SelectJobs(queue.JobSelector{IDs: []string{"blocked", "failed"}, Status: queue.StatusBlocked})
	if len(both) != 1 || both[0].ID != "blocked" {
		t.Errorf("IDs e status devem se combinar (E): %+v", both)
	}

	if _, err := store.SelectJobs(queue.JobSelector{}); err == nil {
		t.Error("seletor vazio casaria com a fila inteira e deve ser recusado")
	}
}

// Issue #5: descartar BLOCKED sem tocar no SQLite à mão, preservando histórico.
func TestDiscardJobs(t *testing.T) {
	store := newStoreWithWatcher(t)
	seedAdminJobs(t, store)

	n, err := store.DiscardJobs([]string{"blocked", "pending", "running", "completed"}, "conflito já resolvido")
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("só BLOCKED e PENDING podem ser descartados; afetou %d", n)
	}

	j := jobStatus(t, store, "blocked")
	if j.Status != queue.StatusFailed {
		t.Errorf("descartado deveria virar FAILED, ficou %s", j.Status)
	}
	if !strings.Contains(j.LastError, "conflito de merge detectado") ||
		!strings.Contains(j.LastError, "descartado manualmente: conflito já resolvido") {
		t.Errorf("o motivo original e o do descarte devem ficar no histórico: %q", j.LastError)
	}

	if s := jobStatus(t, store, "running").Status; s != queue.StatusRunning {
		t.Errorf("job em execução pertence ao worker e não pode ser descartado; ficou %s", s)
	}
	if s := jobStatus(t, store, "blocked2").Status; s != queue.StatusBlocked {
		t.Errorf("job não selecionado foi alterado: %s", s)
	}

	counts, _ := store.CountJobsByStatus()
	if counts[queue.StatusBlocked] != 1 {
		t.Errorf("contador de bloqueados deveria refletir na hora: %d", counts[queue.StatusBlocked])
	}
}

func TestRetryJobs(t *testing.T) {
	store := newStoreWithWatcher(t)
	seedAdminJobs(t, store)

	n, err := store.RetryJobs([]string{"blocked", "failed", "completed", "running"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("só BLOCKED e FAILED voltam para a fila; afetou %d", n)
	}
	for _, id := range []string{"blocked", "failed"} {
		j := jobStatus(t, store, id)
		if j.Status != queue.StatusPending || j.RetryCount != 0 {
			t.Errorf("'%s' deveria voltar a PENDING com tentativas zeradas: %+v", id, j)
		}
		if j.ScheduledFor.After(time.Now().Add(time.Minute)) {
			t.Errorf("'%s' deveria estar agendado para já: %v", id, j.ScheduledFor)
		}
	}
	if s := jobStatus(t, store, "completed").Status; s != queue.StatusCompleted {
		t.Errorf("COMPLETED não deveria voltar à fila: %s", s)
	}
}

func TestPreviewPurgeMatchesPurge(t *testing.T) {
	store := newStoreWithWatcher(t)
	seedAdminJobs(t, store)
	if err := store.RecordPipelineRun(&queue.PipelineRun{ID: "r1", JobID: "completed", WatcherID: "w", PipelineName: "p", Status: "SUCCESS"}); err != nil {
		t.Fatal(err)
	}

	// Retenção de 1ns: tudo que é terminal já está "velho".
	time.Sleep(1100 * time.Millisecond)
	preview, err := store.PreviewPurge(time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Jobs != 2 || preview.Runs != 1 {
		t.Errorf("prévia: esperava 2 jobs (COMPLETED, FAILED) e 1 execução, obteve %+v", preview)
	}

	if counts, _ := store.CountJobsByStatus(); counts[queue.StatusCompleted] != 1 {
		t.Fatal("a prévia não pode apagar nada")
	}

	done, err := store.PurgeOldRecords(time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	if done.Jobs != preview.Jobs || done.Runs != preview.Runs {
		t.Errorf("prévia %+v diverge do que foi apagado %+v", preview, done)
	}
}

// Apagar linhas não encolhe o arquivo do SQLite; Compact precisa encolher.
func TestCompactShrinksDatabase(t *testing.T) {
	store, err := queue.NewSQLiteStore(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.RegisterWatcher(&queue.WatcherRecord{ID: "w", Name: "w", Path: "/tmp/w", Status: queue.WatcherHealthy}); err != nil {
		t.Fatal(err)
	}

	big := strings.Repeat("x", 4000)
	for i := 0; i < 300; i++ {
		id := fmt.Sprintf("j%d", i)
		if err := store.EnqueueJob(&queue.Job{ID: id, WatcherID: "w", PipelineName: "p", PayloadFiles: []string{big}}); err != nil {
			t.Fatal(err)
		}
		if err := store.MarkJobCompleted(id); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(1100 * time.Millisecond)
	if _, err := store.PurgeOldRecords(time.Nanosecond); err != nil {
		t.Fatal(err)
	}

	before, after, err := store.Compact()
	if err != nil {
		t.Fatal(err)
	}
	if after >= before/2 {
		t.Errorf("compactação deveria liberar a maior parte do espaço: %d -> %d bytes", before, after)
	}
}
