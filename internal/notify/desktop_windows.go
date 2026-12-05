//go:build windows

package notify

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"unicode/utf16"

	"github.com/watchflow/watchflow/internal/proc"
)

// No Windows o backend 'desktop' mostra um toast nativo (issue 001). Sem ele,
// um conflito de merge não chegava ao usuário: o watcher parava e o único
// rastro era uma linha no log.

// WatchflowAUMID identifica o WatchFlow para o Windows. O install.ps1 registra
// este ID em HKCU\Software\Classes\AppUserModelId\WatchFlow.Daemon, com
// DisplayName "WatchFlow": é o nome que aparece no cabeçalho do toast.
// Verificado numa máquina real (Windows 11 26200): basta a chave de registro,
// sem atalho no Menu Iniciar. Um ID não registrado tem o toast descartado em
// silêncio, por isso o registro é conferido antes de cada envio.
const WatchflowAUMID = "WatchFlow.Daemon"

// powershellAUMID é o ID do próprio PowerShell, sempre registrado. Sem o
// registro do WatchFlow o alerta ainda aparece, só que se apresenta como
// "Windows PowerShell": degradação de identidade, não de função.
const powershellAUMID = `{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe`

// aumidRegistryKey é onde o install.ps1 registra o WatchflowAUMID.
const aumidRegistryKey = `Software\Classes\AppUserModelId\` + WatchflowAUMID

// toastScript é constante e nunca recebe dado do alerta como código. Título,
// corpo e cenário chegam por variáveis de ambiente, e o XML é montado com
// CreateTextNode, que faz o escape: um nome de arquivo com aspas, '<' ou
// '$(...)' é só texto. Só ASCII aqui, por garantia, embora o transporte por
// -EncodedCommand (UTF-16LE) já não passe por nenhuma página de código.
const toastScript = `$ErrorActionPreference = 'Stop'
$null = [Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime]
$null = [Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime]
$doc = New-Object Windows.Data.Xml.Dom.XmlDocument
$doc.LoadXml('<toast><visual><binding template="ToastGeneric"><text/><text/></binding></visual></toast>')
$texts = $doc.GetElementsByTagName('text')
$null = $texts.Item(0).AppendChild($doc.CreateTextNode($env:WF_TOAST_TITLE))
$null = $texts.Item(1).AppendChild($doc.CreateTextNode($env:WF_TOAST_BODY))
$root = $doc.DocumentElement
if ($env:WF_TOAST_SCENARIO) { $root.SetAttribute('scenario', $env:WF_TOAST_SCENARIO) }
if ($env:WF_TOAST_DURATION) { $root.SetAttribute('duration', $env:WF_TOAST_DURATION) }
$toast = [Windows.UI.Notifications.ToastNotification]::new($doc)
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier($env:WF_TOAST_APPID).Show($toast)
`

// encodedToastScript é o toastScript no formato de -EncodedCommand: base64 de
// UTF-16LE. Evita aspas na linha de comando e não depende de um .ps1 em disco,
// que o PowerShell 5.1 leria como ANSI se faltasse o BOM e corromperia os
// acentos (o defeito que a sonda da issue 001 encontrou).
var encodedToastScript = encodePowerShell(toastScript)

func encodePowerShell(script string) string {
	var buf bytes.Buffer
	for _, u := range utf16.Encode([]rune(script)) {
		_ = binary.Write(&buf, binary.LittleEndian, u)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// desktopNotifier entrega alertas como toast nativo do Windows.
type desktopNotifier struct {
	binary string

	// appID escolhe a identidade do toast; injetável para teste.
	appID func() string

	// run é injetável para permitir teste sem sessão gráfica. Recebe env à
	// parte porque é por ele, e não pelos argumentos, que o conteúdo viaja.
	run func(ctx context.Context, name string, env []string, args ...string) error
}

func newDesktopNotifier() (*desktopNotifier, error) {
	path, err := exec.LookPath("powershell")
	if err != nil {
		return nil, fmt.Errorf("'powershell' não encontrado no PATH: %w", err)
	}
	return &desktopNotifier{binary: path, appID: resolveAppID, run: runWithEnv}, nil
}

// CheckDesktop diz se o backend 'desktop' funciona nesta máquina. err != nil
// significa indisponível (os alertas iriam só para o log); warning descreve
// uma degradação que não impede o alerta. Usado pelo 'watchflow doctor'.
func CheckDesktop() (warning string, err error) {
	if _, err := exec.LookPath("powershell"); err != nil {
		return "", fmt.Errorf("'powershell' não encontrado no PATH")
	}
	if !aumidRegistered() {
		return fmt.Sprintf("o WatchFlow não está registrado para notificações (HKCU\\%s); os alertas aparecem como \"Windows PowerShell\"", aumidRegistryKey), nil
	}
	return "", nil
}

func (d *desktopNotifier) Notify(ctx context.Context, n Notification) error {
	scenario, duration := toastStyle(n.Kind)
	env := []string{
		"WF_TOAST_TITLE=" + oneLine(n.Title),
		"WF_TOAST_BODY=" + desktopBody(n),
		"WF_TOAST_SCENARIO=" + scenario,
		"WF_TOAST_DURATION=" + duration,
		"WF_TOAST_APPID=" + d.appID(),
	}
	args := []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodedToastScript}

	if err := d.run(ctx, d.binary, env, args...); err != nil {
		return fmt.Errorf("falha ao exibir toast: %w", err)
	}
	return nil
}

// toastStyle traduz a urgência do alerta para o toast. Conflito exige ação
// humana: 'urgent' o mantém na tela até ser dispensado, como o expire-time=0
// do Linux. Onde o cenário não é suportado, o Windows o ignora e mostra um
// toast comum.
func toastStyle(kind Kind) (scenario, duration string) {
	switch kind {
	case KindConflict:
		return "urgent", "long"
	case KindError:
		return "", "long"
	default:
		return "", ""
	}
}

// oneLine evita que uma quebra de linha num título vire linhas extras: o
// título do toast é uma linha só.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func resolveAppID() string {
	if aumidRegistered() {
		return WatchflowAUMID
	}
	return powershellAUMID
}

func aumidRegistered() bool {
	key, err := syscall.UTF16PtrFromString(aumidRegistryKey)
	if err != nil {
		return false
	}
	var h syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, key, 0, syscall.KEY_READ, &h) != nil {
		return false
	}
	_ = syscall.RegCloseKey(h)
	return true
}

func runWithEnv(ctx context.Context, name string, env []string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	// Com valores repetidos, exec usa o último: os do alerta vencem qualquer
	// WF_TOAST_* que viesse do ambiente do daemon.
	cmd.Env = append(cmd.Environ(), env...)
	// Obrigatório: o daemon roda sem console, e um powershell sem isto abriria
	// uma janela a cada alerta (ver cmd/watchflow/detach_windows.go).
	proc.HideConsole(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%w: %s", err, truncate(msg, 300))
		}
		return err
	}
	return nil
}
