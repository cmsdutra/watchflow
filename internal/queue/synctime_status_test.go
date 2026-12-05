package queue_test

import (
	"testing"

	"github.com/watchflow/watchflow/internal/queue"
)

// Um job que já estava rodando quando o 'pause' chegou terminava com sucesso e
// gravava HEALTHY por cima de PAUSED (incidente de 2026-11-10).
func TestSyncSuccessPreservesUserAndConflictStates(t *testing.T) {
	cases := []struct {
		before queue.WatcherStatus
		want   queue.WatcherStatus
	}{
		{queue.WatcherPaused, queue.WatcherPaused},
		{queue.WatcherConflictHalted, queue.WatcherConflictHalted},
		{queue.WatcherDegraded, queue.WatcherHealthy},
		{queue.WatcherHealthy, queue.WatcherHealthy},
	}

	for _, c := range cases {
		t.Run(string(c.before), func(t *testing.T) {
			store := newStoreWithWatcher(t)
			if err := store.UpdateWatcherStatus("w", c.before, "motivo"); err != nil {
				t.Fatal(err)
			}
			if err := store.UpdateWatcherSyncTime("w", true, ""); err != nil {
				t.Fatal(err)
			}

			rec, err := store.GetWatcher("w")
			if err != nil {
				t.Fatal(err)
			}
			if rec.Status != c.want {
				t.Errorf("status após sucesso = %s, esperado %s", rec.Status, c.want)
			}
			if rec.LastSuccessSyncAt == nil {
				t.Error("o horário do último sucesso deveria ser registrado em qualquer caso")
			}
		})
	}
}

// Uma falha de sync que não é conflito deixava o watcher HEALTHY: em 2026-11-21
// o cofre passou dois dias sem sincronizar (157 commits atrás do remoto) e o
// 'status' seguia dizendo HEALTHY (issue #6).
func TestSyncFailureDegradesHealthyWatcher(t *testing.T) {
	cases := []struct {
		before queue.WatcherStatus
		want   queue.WatcherStatus
	}{
		{queue.WatcherHealthy, queue.WatcherDegraded},
		{queue.WatcherDegraded, queue.WatcherDegraded},
		// Pausa é decisão do usuário e conflito exige intervenção: uma falha
		// não pode escondê-las, do mesmo jeito que um sucesso não pode.
		{queue.WatcherPaused, queue.WatcherPaused},
		{queue.WatcherConflictHalted, queue.WatcherConflictHalted},
	}

	for _, c := range cases {
		t.Run(string(c.before), func(t *testing.T) {
			store := newStoreWithWatcher(t)
			if err := store.UpdateWatcherStatus("w", c.before, ""); err != nil {
				t.Fatal(err)
			}
			if err := store.UpdateWatcherSyncTime("w", false, "invalid path"); err != nil {
				t.Fatal(err)
			}

			rec, err := store.GetWatcher("w")
			if err != nil {
				t.Fatal(err)
			}
			if rec.Status != c.want {
				t.Errorf("status após falha = %s, esperado %s", rec.Status, c.want)
			}
			if rec.LastFailedSyncAt == nil || rec.LastErrorMessage != "invalid path" {
				t.Errorf("horário e motivo da falha deveriam ser registrados: %+v", rec)
			}
		})
	}
}

// A sequência de falhas é o que diferencia um tropeço de um sync parado há dias,
// e um sucesso precisa zerá-la e devolver o watcher a HEALTHY.
func TestConsecutiveFailuresCountAndReset(t *testing.T) {
	store := newStoreWithWatcher(t)

	for i := 1; i <= 3; i++ {
		if err := store.UpdateWatcherSyncTime("w", false, "falhou"); err != nil {
			t.Fatal(err)
		}
		rec, err := store.GetWatcher("w")
		if err != nil {
			t.Fatal(err)
		}
		if rec.ConsecutiveFailures != i {
			t.Fatalf("após %d falhas, contador = %d", i, rec.ConsecutiveFailures)
		}
	}

	if err := store.UpdateWatcherSyncTime("w", true, ""); err != nil {
		t.Fatal(err)
	}
	rec, err := store.GetWatcher("w")
	if err != nil {
		t.Fatal(err)
	}
	if rec.ConsecutiveFailures != 0 {
		t.Errorf("sucesso deveria zerar o contador, ficou %d", rec.ConsecutiveFailures)
	}
	if rec.Status != queue.WatcherHealthy {
		t.Errorf("sucesso deveria restaurar HEALTHY, ficou %s", rec.Status)
	}
}

// Issue #7: sync parcial (o resto foi, mas um arquivo ficou fora do commit)
// conta como sucesso no horário e na sequência, mas não deixa o watcher HEALTHY.
func TestSyncPartialSuccessStaysDegraded(t *testing.T) {
	store := newStoreWithWatcher(t)
	if err := store.UpdateWatcherSyncTime("w", false, "falha anterior"); err != nil {
		t.Fatal(err)
	}

	if err := store.UpdateWatcherSyncTime("w", true, "1 arquivo(s) fora do commit"); err != nil {
		t.Fatal(err)
	}
	rec, err := store.GetWatcher("w")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != queue.WatcherDegraded {
		t.Errorf("sync parcial deveria deixar DEGRADED, ficou %s", rec.Status)
	}
	if rec.LastErrorMessage != "1 arquivo(s) fora do commit" {
		t.Errorf("o motivo deveria ficar em last_error_message: %q", rec.LastErrorMessage)
	}
	if rec.ConsecutiveFailures != 0 || rec.LastSuccessSyncAt == nil {
		t.Errorf("sync parcial é sucesso: zera a sequência e grava o horário: %+v", rec)
	}

	// Corrigido o nome, o próximo sync completo limpa tudo.
	if err := store.UpdateWatcherSyncTime("w", true, ""); err != nil {
		t.Fatal(err)
	}
	if rec, _ = store.GetWatcher("w"); rec.Status != queue.WatcherHealthy || rec.LastErrorMessage != "" {
		t.Errorf("sync completo deveria restaurar HEALTHY e limpar o motivo: %+v", rec)
	}
}
