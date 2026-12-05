package notify

// O backend 'desktop' tem uma implementação por plataforma, escolhida por
// GOOS e não por configuração: o mesmo config.yaml serve às duas máquinas.
//
//   - desktop_unix.go:    notify-send (libnotify)
//   - desktop_windows.go: toast nativo, via PowerShell + WinRT
//
// Cada uma define desktopNotifier, newDesktopNotifier() e CheckDesktop().
// Aqui fica o que as duas compartilham.

// detailLimit é o quanto do detalhe técnico (saída do git, caminhos) cabe no
// corpo do alerta. O resto continua no log.
const detailLimit = 400

// desktopBody monta o corpo do alerta: a mensagem e, se houver, o detalhe.
func desktopBody(n Notification) string {
	body := n.Message
	if n.Detail != "" {
		body += "\n\n" + truncate(n.Detail, detailLimit)
	}
	return body
}

func urgencyFor(kind Kind) string {
	switch kind {
	case KindConflict:
		// Conflito exige ação humana: o alerta não pode expirar sozinho.
		return "critical"
	case KindError:
		return "normal"
	default:
		return "low"
	}
}

func expireForKind(kind Kind) string {
	if kind == KindConflict {
		// 0 = persiste até o usuário dispensar
		return "0"
	}
	return "10000"
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
