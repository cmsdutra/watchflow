package watcher

// Regressões do deadlock com o backend Windows do fsnotify (issue "WatchFlow
// trava e não responde a pause e status", 2026-11-10). No Windows, a mesma
// goroutine do fsnotify entrega eventos e atende Add/Remove; antes do pump,
// qualquer Add/Remove feito com o leitor dos eventos ocupado travava para
// sempre. Os cenários abaixo travavam de forma reproduzível (B: 3/3; A: 2/3).

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// within falha o teste se fn não terminar no prazo — um deadlock vira falha
// legível em vez de estourar o timeout global do 'go test'.
func within(t *testing.T, limit time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("DEADLOCK: %s não terminou em %s", what, limit)
	}
}

func mkdirs(t *testing.T, root string, n int, nested ...string) {
	t.Helper()
	for i := 0; i < n; i++ {
		parts := append([]string{root, fmt.Sprintf("d%03d", i)}, nested...)
		if err := os.MkdirAll(filepath.Join(parts...), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// Boot: o registro inicial de uma árvore grande, sem ninguém lendo eventos
// ainda (Start não foi chamado), travava em New().
func TestNewLargeTreeDoesNotDeadlock(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, 400, "sub")

	var w *Watcher
	within(t, 30*time.Second, "New() com 800 diretórios", func() {
		var err error
		w, err = New("boot", root)
		if err != nil {
			t.Error(err)
		}
	})
	if w != nil {
		defer func() { _ = w.Close() }()
		if got := len(w.WatchedDirs()); got != 801 {
			t.Errorf("esperava 801 diretórios vigiados, obteve %d", got)
		}
	}
}

// Cenário B (o do incidente): pause com atividade concorrente — o git criando
// e apagando index.lock — fazia Suspend nunca retornar.
func TestSuspendUnderChurnDoesNotDeadlock(t *testing.T) {
	forceSuspendSupport(t)

	root := t.TempDir()
	mkdirs(t, root, 300)

	w, err := New("churn", root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)
	go func() {
		for range w.Events() {
		}
	}()

	stopChurn := make(chan struct{})
	churnDone := make(chan struct{})
	go func() {
		defer close(churnDone)
		for i := 0; ; i++ {
			select {
			case <-stopChurn:
				return
			default:
			}
			p := filepath.Join(root, fmt.Sprintf("d%03d", i%300), "index.lock")
			_ = os.WriteFile(p, []byte("x"), 0o644)
			_ = os.Remove(p)
		}
	}()
	defer func() { close(stopChurn); <-churnDone }()
	time.Sleep(300 * time.Millisecond)

	within(t, 30*time.Second, "Suspend() sob atividade concorrente", w.Suspend)
	if got := len(w.WatchedDirs()); got != 0 {
		t.Errorf("esperava nenhum diretório vigiado após Suspend, obteve %d", got)
	}

	within(t, 30*time.Second, "Resume() sob atividade concorrente", func() {
		if _, err := w.Resume(); err != nil {
			t.Error(err)
		}
	})
	if got := len(w.WatchedDirs()); got != 301 {
		t.Errorf("esperava 301 diretórios vigiados após Resume, obteve %d", got)
	}
}

// Cenário A: pastas criadas em rajada com o watcher rodando. O eventLoop chama
// Add para cada pasta nova; antes do pump ele parava de entregar eventos.
func TestBurstMkdirKeepsDeliveringEvents(t *testing.T) {
	root := canonicalTempDir(t)
	w, err := New("burst", root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)

	got := make(chan string, 16384)
	go func() {
		for ev := range w.Events() {
			select {
			case got <- ev.Path:
			default:
			}
		}
	}()

	for i := 0; i < 200; i++ {
		dir := filepath.Join(root, fmt.Sprintf("n%03d", i), "a", "b")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "f.md"), []byte("x"), 0o644)
	}

	// Sonda: só chega se o watcher continuou vivo depois da rajada.
	probe := filepath.Join(root, "probe.md")
	deadline := time.After(20 * time.Second)
	writeTick := time.NewTicker(time.Second)
	defer writeTick.Stop()
	_ = os.WriteFile(probe, []byte("0"), 0o644)
	for {
		select {
		case p := <-got:
			if p == probe {
				return
			}
		case <-writeTick.C:
			_ = os.WriteFile(probe, []byte(time.Now().String()), 0o644)
		case <-deadline:
			t.Fatal("DEADLOCK: watcher parou de entregar eventos após criação em rajada de pastas")
		}
	}
}

// Pastas inteiramente ignoradas (ex.: .git) não são vigiadas — nem no boot,
// nem quando aparecem depois, nem na varredura de Resume.
func TestSkipDirKeepsIgnoredTreesUnwatched(t *testing.T) {
	forceSuspendSupport(t)

	root := t.TempDir()
	for _, d := range []string{".git/objects/ab", "notas/sub"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	isGit := func(p string) bool {
		return strings.Contains(filepath.ToSlash(p)+"/", "/.git/")
	}

	w, err := New("skip", root, WithSkipDir(isGit))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	assertNoGit := func(stage string) {
		t.Helper()
		for _, d := range w.WatchedDirs() {
			if isGit(d) {
				t.Errorf("%s: diretório ignorado sob monitoramento: %s", stage, d)
			}
		}
	}
	assertNoGit("boot")
	if got := len(w.WatchedDirs()); got != 3 { // root, notas, notas/sub
		t.Errorf("boot: esperava 3 diretórios vigiados, obteve %d (%v)", got, w.WatchedDirs())
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)
	go func() {
		for range w.Events() {
		}
	}()

	// Um repositório aninhado criado depois do boot também não entra.
	if err := os.MkdirAll(filepath.Join(root, "notas", "clone", ".git", "refs"), 0o755); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool {
		for _, d := range w.WatchedDirs() {
			if filepath.Base(d) == "clone" {
				return true
			}
		}
		return false
	})
	assertNoGit("criação dinâmica")

	w.Suspend()
	if _, err := w.Resume(); err != nil {
		t.Fatal(err)
	}
	assertNoGit("resume")
}

func waitFor(t *testing.T, limit time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("condição não satisfeita em %s", limit)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
