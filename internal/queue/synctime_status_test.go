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
