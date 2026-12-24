//go:build !windows

package discord

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"
)

func dialSystemIPC() (io.ReadWriteCloser, error) {
	roots := make([]string, 0, 8)
	for _, env := range []string{"XDG_RUNTIME_DIR", "TMPDIR", "TMP", "TEMP"} {
		if v := os.Getenv(env); v != "" {
			roots = append(roots, v)
		}
	}
	roots = append(roots, "/tmp")

	var lastErr error
	for _, root := range roots {
		for _, sub := range []string{"", "snap.discord", "app/com.discordapp.Discord"} {
			base := root
			if sub != "" {
				base = filepath.Join(root, sub)
			}
			for slot := range 10 {
				path := filepath.Join(base, fmt.Sprintf("discord-ipc-%d", slot))
				conn, err := net.DialTimeout("unix", path, 1500*time.Millisecond)
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
		}
	}
	if lastErr == nil {
		lastErr = os.ErrNotExist
	}
	return nil, fmt.Errorf("discord ipc: desktop client not found: %w", lastErr)
}
