//go:build !windows

package notify

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDesktopUrgencyForConflictIsCritical(t *testing.T) {
	var gotArgs []string

	d := &desktopNotifier{
		binary: "notify-send",
		run: func(_ context.Context, _ string, args ...string) error {
			gotArgs = args
			return nil
		},
	}

	if err := d.Notify(context.Background(), Conflict("vault", "detalhe do conflito")); err != nil {
		t.Fatalf("Notify falhou: %v", err)
	}

	joined := strings.Join(gotArgs, " ")
	if !strings.Contains(joined, "--urgency=critical") {
		t.Errorf("conflito deveria usar urgência critical: %v", gotArgs)
	}
	if !strings.Contains(joined, "--expire-time=0") {
		t.Errorf("alerta de conflito não pode expirar sozinho: %v", gotArgs)
	}
	if !strings.Contains(joined, "--app-name=WatchFlow") {
		t.Errorf("esperava app-name definido: %v", gotArgs)
	}

	// Invariante "sem shell" (README): argumentos como slice, nunca interpolados em shell
	for _, a := range gotArgs {
		if strings.HasPrefix(a, "-c") || a == "sh" || a == "bash" {
			t.Errorf("argumento suspeito de invocação por shell: %q", a)
		}
	}
}

func TestDesktopSuccessIsLowUrgency(t *testing.T) {
	var gotArgs []string
	d := &desktopNotifier{
		binary: "notify-send",
		run: func(_ context.Context, _ string, args ...string) error {
			gotArgs = args
			return nil
		},
	}

	if err := d.Notify(context.Background(), Success("vault", 3, 2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(gotArgs, " "), "--urgency=low") {
		t.Errorf("sucesso deveria ser de baixa urgência: %v", gotArgs)
	}
}
