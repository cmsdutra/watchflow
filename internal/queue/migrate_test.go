package queue_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/watchflow/watchflow/internal/queue"
)

// Um state.db criado antes de consecutive_failures precisa ganhar a coluna ao
// abrir, sem perder os watchers que já tinha: CREATE TABLE IF NOT EXISTS não
// altera tabela existente.
func TestOpenMigratesWatchersFromOlderSchema(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "state.db")

	old, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`
	CREATE TABLE watchers (
	    id TEXT PRIMARY KEY,
	    name TEXT UNIQUE NOT NULL,
	    path TEXT NOT NULL,
	    status TEXT NOT NULL CHECK(status IN ('HEALTHY', 'DEGRADED', 'PAUSED', 'CONFLICT_HALTED')),
	    last_event_at DATETIME,
	    last_success_sync_at DATETIME,
	    last_failed_sync_at DATETIME,
	    last_error_message TEXT,
	    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	INSERT INTO watchers (id, name, path, status) VALUES ('w', 'w', '/tmp/w', 'HEALTHY');
	`); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()

	// Duas aberturas: a segunda prova que a migração é idempotente.
	for i := 0; i < 2; i++ {
		store, err := queue.NewSQLiteStore(dbPath)
		if err != nil {
			t.Fatalf("abertura %d: %v", i+1, err)
		}
		if err := store.UpdateWatcherSyncTime("w", false, "falhou"); err != nil {
			t.Fatal(err)
		}
		rec, err := store.GetWatcher("w")
		if err != nil {
			t.Fatal(err)
		}
		if rec == nil || rec.ConsecutiveFailures != i+1 {
			t.Fatalf("abertura %d: watcher migrado = %+v", i+1, rec)
		}
		_ = store.Close()
	}
}
