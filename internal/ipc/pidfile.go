package ipc

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// PIDFileName é o arquivo, ao lado do socket, com o PID do daemon dono dele.
const PIDFileName = "watchflow.pid"

// PIDFilePath deriva o caminho do arquivo de PID a partir do socket. Fica no
// mesmo diretório porque é o único caminho que cliente e daemon já conhecem
// em comum, sem precisar carregar a configuração inteira.
func PIDFilePath(socketPath string) string {
	return filepath.Join(filepath.Dir(filepath.Clean(socketPath)), PIDFileName)
}

// WritePIDFile registra o PID do processo corrente. Só deve ser chamado depois
// que o socket foi vinculado — é isso que prova que esta instância venceu a
// trava de processo único e que o PID gravado é de fato o dono do socket.
func WritePIDFile(socketPath string) error {
	path := PIDFilePath(socketPath)
	if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		return fmt.Errorf("falha ao gravar arquivo de PID '%s': %w", path, err)
	}
	return nil
}

// RemovePIDFile apaga o arquivo de PID se ele ainda pertencer a este processo.
func RemovePIDFile(socketPath string) {
	path := PIDFilePath(socketPath)
	if pid, err := ReadPIDFile(socketPath); err == nil && pid == os.Getpid() {
		_ = os.Remove(path)
	}
}

// ReadPIDFile lê o PID registrado pelo daemon.
func ReadPIDFile(socketPath string) (int, error) {
	data, err := os.ReadFile(PIDFilePath(socketPath))
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("arquivo de PID com conteúdo inválido: %q", strings.TrimSpace(string(data)))
	}
	return pid, nil
}
