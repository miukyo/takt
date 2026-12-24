//go:build windows

package discord

import (
	"fmt"
	"io"
	"os"
)

func dialSystemIPC() (io.ReadWriteCloser, error) {
	var lastErr error
	for slot := range 10 {
		path := fmt.Sprintf(`\\.\pipe\discord-ipc-%d`, slot)
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err == nil {
			return f, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = os.ErrNotExist
	}
	return nil, fmt.Errorf("discord ipc: desktop client not found: %w", lastErr)
}
