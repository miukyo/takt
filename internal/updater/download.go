package updater

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	partialSuffix          = ".part"
	downloadBufSize        = 64 * 1024
	progressEmitBytes      = 64 * 1024
	progressEmitIntervalMs = 60
)

type retryableError struct {
	err error
}

func (e retryableError) Error() string { return e.err.Error() }
func (e retryableError) Unwrap() error { return e.err }

// DownloadOptions configures a resumable, SHA-256 verified APK download.
type DownloadOptions struct {
	URL            string
	Version        string
	CacheDir       string
	ExpectedSize   int64
	ExpectedSHA256 string
	UserAgent      string
	MaxRetries     int
	RetryBaseDelay time.Duration
	OnProgress     func(downloaded, total int64, fraction float32)
	OnVerifying    func()
	VerifyPackage  func(path string) error
}

// CleanCache removes non-.part regular files in cacheDir while keeping resumable .part downloads.
func CleanCache(cacheDir string) {
	cacheDir = strings.TrimSpace(cacheDir)
	if cacheDir == "" {
		return
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || strings.HasSuffix(entry.Name(), partialSuffix) {
			continue
		}
		_ = os.Remove(filepath.Join(cacheDir, entry.Name()))
	}
}

// VerifyFileSHA256 checks expectedSize (when > 0) and computes the file's lowercase SHA-256 hex digest.
// If expectedSHA256 is non-empty, it compares in constant time.
func VerifyFileSHA256(path string, expectedSize int64, expectedSHA256 string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("stat downloaded APK: %w", err)
	}
	if expectedSize > 0 && info.Size() != expectedSize {
		return "", fmt.Errorf("downloaded APK size (%d bytes) does not match release (%d bytes)", info.Size(), expectedSize)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open downloaded APK: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.CopyBuffer(h, f, make([]byte, downloadBufSize)); err != nil {
		return "", fmt.Errorf("hash downloaded APK: %w", err)
	}
	actual := hex.EncodeToString(h.Sum(nil))
	want := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if want != "" && subtle.ConstantTimeCompare([]byte(actual), []byte(want)) != 1 {
		return "", errors.New("downloaded APK failed its SHA-256 check")
	}
	return actual, nil
}

// DownloadAPK streams opts.URL into a resumable .part file in opts.CacheDir, verifies
// size, SHA-256, and optional package integrity, then renames it into place.
func DownloadAPK(ctx context.Context, client *http.Client, opts DownloadOptions) (finalPath, actualSHA string, err error) {
	if client == nil {
		client = http.DefaultClient
	}
	if strings.TrimSpace(opts.URL) == "" {
		return "", "", errors.New("download URL is empty")
	}
	if strings.TrimSpace(opts.CacheDir) == "" {
		return "", "", errors.New("update cache directory is empty")
	}
	if err := os.MkdirAll(opts.CacheDir, 0o755); err != nil {
		return "", "", fmt.Errorf("create update cache dir: %w", err)
	}

	safeVer := sanitizeVersionFilename(opts.Version)
	targetName := "takt-" + safeVer + ".apk"
	finalPath = filepath.Join(opts.CacheDir, targetName)
	partialPath := finalPath + partialSuffix

	// Drop stale APKs and any .part files belonging to other versions.
	if entries, err := os.ReadDir(opts.CacheDir); err == nil {
		partialName := targetName + partialSuffix
		for _, entry := range entries {
			if entry.IsDir() || entry.Name() == partialName {
				continue
			}
			_ = os.Remove(filepath.Join(opts.CacheDir, entry.Name()))
		}
	}

	maxRetries := opts.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	retryBase := opts.RetryBaseDelay
	if retryBase <= 0 {
		retryBase = defaultRetryBaseDelay
	}

	attempt := 0
	for {
		err := transferOnce(ctx, client, opts, partialPath)
		if err == nil {
			if opts.OnVerifying != nil {
				opts.OnVerifying()
			}
			actualSHA, err = VerifyFileSHA256(partialPath, opts.ExpectedSize, opts.ExpectedSHA256)
			if err != nil {
				_ = os.Remove(partialPath)
				return "", "", err
			}
			if opts.VerifyPackage != nil {
				if err := opts.VerifyPackage(partialPath); err != nil {
					_ = os.Remove(partialPath)
					return "", "", err
				}
			}
			if err := replaceFile(partialPath, finalPath); err != nil {
				return "", "", fmt.Errorf("save downloaded update: %w", err)
			}
			return finalPath, actualSHA, nil
		}
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		var re retryableError
		if !errors.As(err, &re) || attempt >= maxRetries {
			return "", "", err
		}
		delay := retryBase << attempt
		attempt++
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", "", ctx.Err()
		case <-timer.C:
		}
	}
}

func transferOnce(ctx context.Context, client *http.Client, opts DownloadOptions, partialPath string) error {
	var have int64
	if info, err := os.Stat(partialPath); err == nil && !info.IsDir() {
		have = info.Size()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, opts.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept-Encoding", "identity")
	if opts.UserAgent != "" {
		req.Header.Set("User-Agent", opts.UserAgent)
	}
	if have > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(have, 10)+"-")
	}

	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return retryableError{err: fmt.Errorf("download request failed: %w", err)}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		if size, ok := parseTotalFromContentRange(resp.Header.Get("Content-Range")); ok && size == have {
			if opts.OnProgress != nil {
				opts.OnProgress(have, size, 1)
			}
			return nil
		}
		_ = os.Remove(partialPath)
		return retryableError{err: errors.New("stale partial download restarted")}
	}
	if isTransientHTTP(resp.StatusCode) {
		return retryableError{err: fmt.Errorf("download failed: HTTP %d", resp.StatusCode)}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}

	resumed := resp.StatusCode == http.StatusPartialContent && have > 0
	if resumed {
		start, ok := parseStartFromContentRange(resp.Header.Get("Content-Range"))
		if !ok || start != have {
			_ = os.Remove(partialPath)
			return retryableError{err: errors.New("server resumed from the wrong byte offset")}
		}
	}

	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	offset := int64(0)
	if resumed {
		flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
		offset = have
	}
	out, err := os.OpenFile(partialPath, flags, 0o644)
	if err != nil {
		return fmt.Errorf("open partial update file: %w", err)
	}

	total := opts.ExpectedSize
	if resp.ContentLength > 0 {
		total = offset + resp.ContentLength
	}
	written := offset
	lastEmitBytes := written
	lastEmitAt := time.Now()
	emitProgress := func(force bool) {
		if opts.OnProgress == nil {
			return
		}
		if !force && written-lastEmitBytes < progressEmitBytes && time.Since(lastEmitAt) < progressEmitIntervalMs*time.Millisecond {
			return
		}
		var frac float32
		if total > 0 {
			frac = float32(float64(written) / float64(total))
			if frac < 0 {
				frac = 0
			} else if frac > 1 {
				frac = 1
			}
		}
		opts.OnProgress(written, total, frac)
		lastEmitBytes = written
		lastEmitAt = time.Now()
	}

	if resumed && total > 0 {
		emitProgress(true)
	}

	buf := make([]byte, downloadBufSize)
	var copyErr error
	for {
		if ctx.Err() != nil {
			copyErr = ctx.Err()
			break
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			wn, writeErr := out.Write(buf[:n])
			written += int64(wn)
			if writeErr != nil {
				copyErr = fmt.Errorf("write partial update: %w", writeErr)
				break
			}
			emitProgress(false)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			if ctx.Err() != nil {
				copyErr = ctx.Err()
			} else {
				copyErr = retryableError{err: fmt.Errorf("download interrupted: %w", readErr)}
			}
			break
		}
	}
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return fmt.Errorf("close partial update: %w", closeErr)
	}
	if total > 0 && written != total {
		return retryableError{err: fmt.Errorf("connection closed early (%d/%d bytes)", written, total)}
	}
	emitProgress(true)
	return nil
}

func isTransientHTTP(code int) bool {
	return code == http.StatusRequestTimeout ||
		code == http.StatusTooEarly ||
		code == http.StatusTooManyRequests ||
		code >= 500
}

func parseTotalFromContentRange(header string) (int64, bool) {
	_, after, ok := strings.Cut(header, "/")
	if !ok {
		return 0, false
	}
	after = strings.TrimSpace(after)
	if after == "" || after == "*" {
		return 0, false
	}
	n, err := strconv.ParseInt(after, 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func parseStartFromContentRange(header string) (int64, bool) {
	h := strings.TrimSpace(header)
	if len(h) < 6 || !strings.EqualFold(h[:6], "bytes ") {
		return 0, false
	}
	rangePart, _, _ := strings.Cut(strings.TrimSpace(h[6:]), "/")
	startStr, _, ok := strings.Cut(rangePart, "-")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(startStr), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func sanitizeVersionFilename(version string) string {
	v := strings.TrimSpace(strings.TrimPrefix(version, "v"))
	if v == "" {
		return "latest"
	}
	var b strings.Builder
	b.Grow(len(v))
	for i := range len(v) {
		ch := v[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') ||
			ch == '.' || ch == '_' || ch == '+' || ch == '-' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func replaceFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	_ = os.Remove(dst)
	return os.Rename(src, dst)
}
