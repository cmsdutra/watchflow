//go:build !windows

package main

import "errors"

// isWatchflowProcess só é necessária no caminho '--detach', exclusivo do
// Windows. Fora dele a supervisão é do systemd (Restart=, WatchdogSec=).
func isWatchflowProcess(_ int) (bool, error) {
	return false, errors.New("verificação de processo disponível apenas no Windows")
}
