//go:build !windows

package notify

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/watchflow/watchflow/internal/proc"
)

// notifySendBinary é o utilitário padrão de notificação desktop no Linux.
const notifySendBinary = "notify-send"

// desktopNotifier entrega alertas via notify-send (libnotify).
type desktopNotifier struct {
	binary string

	// run é injetável para permitir teste sem sessão gráfica.
	run func(ctx context.Context, name string, args ...string) error
}

func newDesktopNotifier() (*desktopNotifier, error) {
	path, err := exec.LookPath(notifySendBinary)
	if err != nil {
		return nil, fmt.Errorf("'%s' não encontrado no PATH: %w", notifySendBinary, err)
	}

	return &desktopNotifier{binary: path, run: runCommand}, nil
}

// CheckDesktop diz se o backend 'desktop' funciona nesta máquina. err != nil
// significa indisponível (os alertas iriam só para o log); warning descreve
// uma degradação que não impede o alerta. Usado pelo 'watchflow doctor'.
func CheckDesktop() (warning string, err error) {
	if _, err := exec.LookPath(notifySendBinary); err != nil {
		return "", fmt.Errorf("'%s' não encontrado no PATH (instale o pacote libnotify-bin ou equivalente)", notifySendBinary)
	}
	return "", nil
}

func (d *desktopNotifier) Notify(ctx context.Context, n Notification) error {
	// Argumentos passados como slice: nunca interpolados em shell (invariante "sem shell", no README).
	args := []string{
		"--app-name=WatchFlow",
		"--urgency=" + urgencyFor(n.Kind),
		"--expire-time=" + expireForKind(n.Kind),
		n.Title,
		desktopBody(n),
	}

	if err := d.run(ctx, d.binary, args...); err != nil {
		return fmt.Errorf("falha ao executar %s: %w", notifySendBinary, err)
	}
	return nil
}

func runCommand(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	proc.HideConsole(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}
