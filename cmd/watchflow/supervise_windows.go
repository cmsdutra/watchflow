//go:build windows

package main

import (
	"errors"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// isWatchflowProcess confirma, pelo caminho da imagem, que o PID é um processo
// do WatchFlow (watchflow.exe ou o lançador watchfloww.exe).
func isWatchflowProcess(pid int) (bool, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		// Processo inexistente: não há o que encerrar, e não é do WatchFlow.
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return false, nil
		}
		return false, err
	}
	defer func() { _ = windows.CloseHandle(h) }()

	buf := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return false, err
	}

	name := strings.ToLower(filepath.Base(windows.UTF16ToString(buf[:size])))
	return name == "watchflow.exe" || name == "watchfloww.exe", nil
}
