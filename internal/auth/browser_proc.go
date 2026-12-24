package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

type commandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)
type unlockWaiter func(ctx context.Context, path string, maxWait time.Duration)

// BrowserProcessNames returns OS-specific executable/process names for browser.
func BrowserProcessNames(browser string) []string {
	return browserProcessNamesForOS(runtime.GOOS, browser)
}

func browserProcessNamesForOS(goos, browser string) []string {
	key := strings.ToLower(strings.TrimSpace(browser))
	switch goos {
	case "windows":
		switch key {
		case "chrome":
			return []string{"chrome.exe"}
		case "chromium":
			return []string{"chrome.exe", "chromium.exe"}
		case "edge":
			return []string{"msedge.exe"}
		case "brave":
			return []string{"brave.exe"}
		case "opera":
			return []string{"opera.exe"}
		case "firefox":
			return []string{"firefox.exe"}
		}
	case "darwin":
		switch key {
		case "chrome":
			return []string{"Google Chrome"}
		case "chromium":
			return []string{"Chromium"}
		case "edge":
			return []string{"Microsoft Edge"}
		case "brave":
			return []string{"Brave Browser"}
		case "opera":
			return []string{"Opera"}
		case "firefox":
			return []string{"firefox"}
		case "safari":
			return []string{"Safari"}
		}
	default:
		switch key {
		case "chrome":
			return []string{"chrome", "google-chrome"}
		case "chromium":
			return []string{"chromium", "chromium-browser"}
		case "edge":
			return []string{"msedge", "microsoft-edge"}
		case "brave":
			return []string{"brave", "brave-browser"}
		case "opera":
			return []string{"opera"}
		case "firefox":
			return []string{"firefox"}
		}
	}
	return nil
}

// CanCloseBrowser reports whether Takt knows how to terminate background processes for browser.
func CanCloseBrowser(browser string) bool {
	return len(BrowserProcessNames(browser)) > 0
}

// CloseBrowserProcesses terminates running background processes for browser via a hidden
// command and waits briefly for cookieFilePath to become readable.
func CloseBrowserProcesses(ctx context.Context, browser, cookieFilePath string) error {
	return closeBrowserProcessesWith(ctx, runtime.GOOS, browser, cookieFilePath, runHiddenCommand, waitCookieFileUnlocked)
}

func closeBrowserProcessesWith(
	ctx context.Context,
	goos, browser, cookieFilePath string,
	runFn commandRunner,
	waitFn unlockWaiter,
) error {
	procs := browserProcessNamesForOS(goos, browser)
	if len(procs) == 0 {
		return fmt.Errorf("Closing %s processes automatically is not supported on this platform.", BrowserDisplayName(browser))
	}

	var errs []error
	for _, proc := range procs {
		var (
			out []byte
			err error
		)
		if goos == "windows" {
			out, err = runFn(ctx, "cmd", "/C", "taskkill", "/F", "/IM", proc, "/T")
			if err != nil && !isBenignWindowsTaskkillErr(err, string(out)) {
				errs = append(errs, fmt.Errorf("failed to close %s (%s): %w", BrowserDisplayName(browser), proc, err))
			}
		} else {
			out, err = runFn(ctx, "pkill", "-x", proc)
			if err != nil && !isBenignPkillErr(err, string(out)) {
				errs = append(errs, fmt.Errorf("failed to close %s (%s): %w", BrowserDisplayName(browser), proc, err))
			}
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if waitFn != nil {
		waitFn(ctx, cookieFilePath, 2*time.Second)
	}
	return nil
}

func isBenignWindowsTaskkillErr(err error, output string) bool {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 128 {
		return true
	}
	msg := strings.ToLower(output + " " + err.Error())
	return strings.Contains(msg, "not found") ||
		strings.Contains(msg, "no running instance") ||
		strings.Contains(msg, "no tasks")
}

func isBenignPkillErr(err error, output string) bool {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return true
	}
	msg := strings.ToLower(output + " " + err.Error())
	return strings.Contains(msg, "no process")
}

func runHiddenCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	hideConsoleWindow(cmd)
	return cmd.CombinedOutput()
}

func waitCookieFileUnlocked(ctx context.Context, path string, maxWait time.Duration) {
	path = strings.TrimSpace(path)
	if path == "" || maxWait <= 0 {
		return
	}
	deadline := time.Now().Add(maxWait)
	for {
		f, err := os.Open(path)
		if err == nil {
			_ = f.Close()
			return
		}
		if time.Now().After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}
