package main

import (
	"strings"
	"testing"
	"time"
)

// Issue #5: a prévia vem primeiro, e a execução leva só os IDs exibidos.
func TestCLI_JobsDiscardByStatus(t *testing.T) {
	sockPath := setupMockIPCServer(t)
	takeAdminCalls()

	out, err := executeCommand("jobs", "discard", "--status", "blocked", "--yes", "--socket", sockPath)
	if err != nil {
		t.Fatalf("discard falhou: %v\n%s", err, out)
	}
	for _, part := range []string{"job_blocked", "ignorado: job_running (RUNNING)", "✔ 1 job(s) descartados"} {
		if !strings.Contains(out, part) {
			t.Errorf("faltou %q na saída:\n%s", part, out)
		}
	}

	calls := takeAdminCalls()
	want := []string{
		"discard dry=true ids=[] status=BLOCKED",
		"discard dry=false ids=[job_blocked] status=",
	}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("chamadas ao daemon:\n%s\nesperado:\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
}

func TestCLI_JobsDryRun(t *testing.T) {
	sockPath := setupMockIPCServer(t)
	takeAdminCalls()

	if _, err := executeCommand("jobs", "discard", "job_blocked", "--dry-run", "--socket", sockPath); err != nil {
		t.Fatal(err)
	}
	calls := takeAdminCalls()
	if len(calls) != 1 || !strings.Contains(calls[0], "dry=true") {
		t.Errorf("--dry-run só pode consultar: %v", calls)
	}
}

// Sem --yes e sem terminal (como em teste, script ou cron), não altera nada.
func TestCLI_JobsNoConfirm(t *testing.T) {
	sockPath := setupMockIPCServer(t)
	takeAdminCalls()

	_, err := executeCommand("jobs", "discard", "--status", "BLOCKED", "--socket", sockPath)
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Errorf("esperava recusa pedindo --yes, obteve %v", err)
	}
	for _, c := range takeAdminCalls() {
		if strings.Contains(c, "dry=false") {
			t.Errorf("nada deveria ser alterado sem confirmação: %s", c)
		}
	}
}

func TestCLI_JobsDiscardRequiresSelector(t *testing.T) {
	sockPath := setupMockIPCServer(t)
	if _, err := executeCommand("jobs", "discard", "--yes", "--socket", sockPath); err == nil {
		t.Error("sem IDs nem --status o comando valeria para a fila inteira e deve ser recusado")
	}
}

func TestCLI_JobsPrune(t *testing.T) {
	sockPath := setupMockIPCServer(t)
	takeAdminCalls()

	out, err := executeCommand("jobs", "prune", "--older-than", "30d", "--yes", "--socket", sockPath)
	if err != nil {
		t.Fatalf("prune falhou: %v\n%s", err, out)
	}
	if !strings.Contains(out, "removidos 10 job(s)") || !strings.Contains(out, "banco:") {
		t.Errorf("saída do prune:\n%s", out)
	}
	calls := takeAdminCalls()
	if len(calls) != 2 || calls[0] != "prune dry=true age=2592000" || calls[1] != "prune dry=false age=2592000" {
		t.Errorf("chamadas: %v", calls)
	}
}

func TestParseAge(t *testing.T) {
	ok := map[string]time.Duration{"30d": 30 * 24 * time.Hour, "1.5d": 36 * time.Hour, "12h": 12 * time.Hour, "90m": 90 * time.Minute}
	for in, want := range ok {
		if got, err := parseAge(in); err != nil || got != want {
			t.Errorf("parseAge(%q) = %v, %v; esperado %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "d", "-3d", "0h", "trinta dias"} {
		if _, err := parseAge(in); err == nil {
			t.Errorf("parseAge(%q) deveria falhar", in)
		}
	}
}
