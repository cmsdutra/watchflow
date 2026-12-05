//go:build windows

package notify

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

type capturedRun struct {
	name string
	env  []string
	args []string
}

func captureNotifier(appID string) (*desktopNotifier, *capturedRun) {
	got := &capturedRun{}
	return &desktopNotifier{
		binary: "powershell",
		appID:  func() string { return appID },
		run: func(_ context.Context, name string, env []string, args ...string) error {
			got.name, got.env, got.args = name, env, args
			return nil
		},
	}, got
}

func envValue(env []string, key string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

// Issue 001, critério 4: nenhum dado do alerta vai para a linha de comando.
// Um título com metacaracteres produz exatamente os mesmos argumentos.
func TestToastNeverPutsAlertDataOnCommandLine(t *testing.T) {
	d, plain := captureNotifier(WatchflowAUMID)
	if err := d.Notify(context.Background(), Failure("vault", "pipe", "detalhe")); err != nil {
		t.Fatal(err)
	}

	hostile := `"; Remove-Item C:\ -Recurse $(calc) <x>&amp; ` + "`whoami`"
	d2, evil := captureNotifier(WatchflowAUMID)
	if err := d2.Notify(context.Background(), Conflict(hostile, hostile)); err != nil {
		t.Fatal(err)
	}

	if strings.Join(plain.args, "\x00") != strings.Join(evil.args, "\x00") {
		t.Errorf("o conteúdo do alerta alterou a linha de comando:\n%q\n%q", plain.args, evil.args)
	}
	for _, a := range evil.args {
		if strings.Contains(a, "Remove-Item") || strings.Contains(a, "vault") {
			t.Errorf("dado do alerta na linha de comando: %q", a)
		}
	}
	if i := indexOf(evil.args, "-EncodedCommand"); i < 0 || evil.args[i+1] != encodedToastScript {
		t.Errorf("esperava o script constante via -EncodedCommand: %q", evil.args)
	}

	// O conteúdo chega íntegro, por variável de ambiente.
	if got := envValue(evil.env, "WF_TOAST_BODY"); !strings.Contains(got, hostile) {
		t.Errorf("corpo deveria trafegar intacto pelo ambiente: %q", got)
	}
	if got := envValue(evil.env, "WF_TOAST_TITLE"); !strings.Contains(got, "$(calc)") {
		t.Errorf("título deveria trafegar intacto pelo ambiente: %q", got)
	}
}

func TestToastStyleByKind(t *testing.T) {
	cases := []struct {
		n                  Notification
		scenario, duration string
	}{
		{Conflict("v", "d"), "urgent", "long"},
		{Failure("v", "p", "d"), "", "long"},
		{Success("v", 1, time.Second), "", ""},
	}
	for _, c := range cases {
		d, got := captureNotifier(WatchflowAUMID)
		if err := d.Notify(context.Background(), c.n); err != nil {
			t.Fatal(err)
		}
		if s := envValue(got.env, "WF_TOAST_SCENARIO"); s != c.scenario {
			t.Errorf("%s: cenário = %q, esperado %q", c.n.Kind, s, c.scenario)
		}
		if s := envValue(got.env, "WF_TOAST_DURATION"); s != c.duration {
			t.Errorf("%s: duração = %q, esperado %q", c.n.Kind, s, c.duration)
		}
	}
}

func TestToastUsesResolvedIdentity(t *testing.T) {
	d, got := captureNotifier(powershellAUMID)
	_ = d.Notify(context.Background(), Conflict("v", "d"))
	if envValue(got.env, "WF_TOAST_APPID") != powershellAUMID {
		t.Errorf("deveria usar a identidade resolvida: %q", got.env)
	}
}

// O script precisa ser exatamente o que o PowerShell vai decodificar, e só
// ASCII: acento num script é o defeito de codificação que a issue registrou.
func TestEncodedToastScriptRoundTrip(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(encodedToastScript)
	if err != nil || len(raw)%2 != 0 {
		t.Fatalf("base64 inválido: %v", err)
	}
	u := make([]uint16, len(raw)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(raw[2*i:])
	}
	if string(utf16.Decode(u)) != toastScript {
		t.Error("o script decodificado difere do original")
	}
	for i, r := range toastScript {
		if r > 0x7e && r != '\n' {
			t.Fatalf("caractere não ASCII no script na posição %d: %q", i, r)
		}
	}
}

// Executa o PowerShell de verdade com um ID de app não registrado: o Windows
// descarta o toast em silêncio (verificado na máquina real), então nada
// aparece na tela, mas script, codificação e WinRT são exercitados de ponta a
// ponta. Pulado no CI, que não tem sessão interativa.
func TestToastScriptRunsInPowerShell(t *testing.T) {
	if os.Getenv("CI") != "" {
		t.Skip("sem sessão interativa no CI")
	}
	ps, err := exec.LookPath("powershell")
	if err != nil {
		t.Skip("powershell ausente")
	}

	d := &desktopNotifier{
		binary: ps,
		appID:  func() string { return "WatchFlow.Teste.NaoRegistrado" },
		run:    runWithEnv,
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()

	start := time.Now()
	n := Conflict(`cofre "teste"`, `caminho com acento e <xml> & $(nada): Reunião/ata.md`)
	if err := d.Notify(ctx, n); err != nil {
		t.Fatalf("o script falhou no PowerShell real: %v", err)
	}
	if el := time.Since(start); el > sendTimeout {
		t.Errorf("envio levou %s, acima do sendTimeout", el)
	}
}

func indexOf(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}
	return -1
}
