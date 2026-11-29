package logging

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const retentionDays = 7
const dailyPrefix = "split-tunnel-"
const dateLayout = "2006-01-02"
const defaultMaxFileBytes int64 = 20 * 1024 * 1024

// DailyWriter keeps today's log and the previous six local calendar days.
type DailyWriter struct {
	mu                   sync.Mutex
	baseDir              string
	logDir               string
	file                 *os.File
	path                 string
	day                  string
	part                 uint64
	size                 int64
	maxFileBytes         int64
	capacityWarningBytes int64
	capacityWarningDay   string
	now                  func() time.Time
	reportError          func(error)
	closed               bool
}

func NewDailyWriter(baseDir string, reportError func(error)) (*DailyWriter, error) {
	return newDailyWriter(baseDir, time.Now, reportError)
}

func newDailyWriter(baseDir string, now func() time.Time, reportError func(error)) (*DailyWriter, error) {
	root, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}
	w := &DailyWriter{
		baseDir: root, logDir: filepath.Join(root, "logs"), now: now, reportError: reportError,
		maxFileBytes: defaultMaxFileBytes, capacityWarningBytes: defaultCapacityWarningBytes,
	}
	if err := validateDirectoryTree(w.logDir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(w.logDir, 0755); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	warning, err := w.rotateLocked(now())
	w.report(warning)
	if err != nil {
		return nil, err
	}
	return w, nil
}

func (w *DailyWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return 0, os.ErrClosed
	}
	warning, err := w.rotateLocked(w.now())
	n := 0
	if err == nil {
		partWarning, partErr := w.rotateForWriteLocked(int64(len(p)))
		warning = errors.Join(warning, partWarning)
		err = partErr
		if err == nil {
			n, err = w.file.Write(p)
			w.size += int64(n)
			if err != nil {
				err = fmt.Errorf("write daily log %s: %w", w.path, err)
			}
		}
	}
	w.mu.Unlock()
	w.report(errors.Join(warning, err))
	return n, err
}

// Path also rolls over an idle logger before the user opens today's file.
func (w *DailyWriter) Path() (string, error) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return "", os.ErrClosed
	}
	warning, err := w.rotateLocked(w.now())
	path := w.path
	w.mu.Unlock()
	w.report(errors.Join(warning, err))
	if err != nil {
		return "", err
	}
	return path, nil
}

// Maintain allows an idle application to rotate and expire logs each day.
// Failures are returned and also sent to the error reporter.
func (w *DailyWriter) Maintain() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return os.ErrClosed
	}
	now := w.now()
	previousDay := w.day
	warning, err := w.rotateLocked(now)
	if err == nil && previousDay == w.day {
		// Retry expiry after a locked file or another cleanup failure is resolved.
		warning = errors.Join(warning, w.cleanupExpired(now))
	}
	w.mu.Unlock()
	err = errors.Join(warning, err)
	w.report(err)
	return err
}

func (w *DailyWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	return w.file.Close()
}

func (w *DailyWriter) report(err error) {
	if err != nil && w.reportError != nil {
		// The reporter must not write through this writer or the standard logger.
		w.reportError(err)
	}
}

func (w *DailyWriter) rotateLocked(now time.Time) (warning, err error) {
	day := now.Format(dateLayout)
	if w.file != nil && day == w.day {
		return nil, nil
	}
	if err := validateDirectoryTree(w.logDir); err != nil {
		return nil, fmt.Errorf("inspect log directory: %w", err)
	}
	part, err := w.latestPartLocked(day)
	if err != nil {
		return nil, err
	}
	warning, err = w.openPartLocked(day, part)
	if err != nil {
		return warning, err
	}
	warning = errors.Join(warning, w.cleanupExpired(now))
	return warning, nil
}

// A Write contains one complete log record, so move it before writing when the
// current part cannot fit it. An oversized record is kept intact and reported.
func (w *DailyWriter) rotateForWriteLocked(recordBytes int64) (warning, err error) {
	if recordBytes == 0 {
		return nil, nil
	}
	if recordBytes > w.maxFileBytes {
		warning = fmt.Errorf("log record size %d bytes exceeds log part limit %d bytes", recordBytes, w.maxFileBytes)
	}
	if w.size == 0 || recordBytes <= w.maxFileBytes-w.size {
		return warning, nil
	}
	if w.part == ^uint64(0) {
		return warning, errors.New("daily log part number exhausted")
	}
	partWarning, err := w.openPartLocked(w.day, w.part+1)
	return errors.Join(warning, partWarning), err
}

func dailyName(day string, part uint64) string {
	if part == 0 {
		return dailyPrefix + day + ".log"
	}
	return fmt.Sprintf("%s%s.%03d.log", dailyPrefix, day, part)
}

func (w *DailyWriter) latestPartLocked(day string) (uint64, error) {
	entries, err := os.ReadDir(w.logDir)
	if err != nil {
		return 0, fmt.Errorf("scan daily log parts: %w", err)
	}
	var latest uint64
	for _, entry := range entries {
		date, part, managed := dailyPart(entry.Name())
		if !managed || date != day {
			continue
		}
		path := filepath.Join(w.logDir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil {
			return 0, fmt.Errorf("inspect daily log part %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return 0, fmt.Errorf("daily log part must be a regular file: %s", path)
		}
		if part > latest {
			latest = part
		}
	}
	return latest, nil
}

func (w *DailyWriter) openPartLocked(day string, part uint64) (warning, err error) {
	if err := validateDirectoryTree(w.logDir); err != nil {
		return nil, fmt.Errorf("inspect log directory: %w", err)
	}
	path := filepath.Join(w.logDir, dailyName(day, part))
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect daily log: %w", err)
	}
	if err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("daily log must be a regular file: %s", path)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, fmt.Errorf("open daily log %s: %w", path, err)
	}
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		if err != nil {
			return nil, fmt.Errorf("inspect opened daily log %s: %w", path, err)
		}
		return nil, fmt.Errorf("opened daily log must be a regular file: %s", path)
	}
	if w.file != nil {
		if err := w.file.Close(); err != nil {
			warning = fmt.Errorf("close previous daily log: %w", err)
		}
	}
	w.file, w.path, w.day, w.part, w.size = f, path, day, part, info.Size()
	return warning, nil
}

func validateDirectoryTree(path string) error {
	for {
		info, err := os.Lstat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect log directory %s: %w", path, err)
		}
		if err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return fmt.Errorf("log directory must not contain links or non-directories: %s", path)
		}
		parent := filepath.Dir(path)
		if parent == path {
			return nil
		}
		path = parent
	}
}

func dailyDate(name string) (string, bool) {
	date, _, ok := dailyPart(name)
	return date, ok
}

func dailyPart(name string) (string, uint64, bool) {
	if !strings.HasPrefix(name, dailyPrefix) || !strings.HasSuffix(name, ".log") {
		return "", 0, false
	}
	body := strings.TrimSuffix(strings.TrimPrefix(name, dailyPrefix), ".log")
	if len(body) < len(dateLayout) {
		return "", 0, false
	}
	date := body[:len(dateLayout)]
	parsed, err := time.Parse(dateLayout, date)
	if err != nil || parsed.Format(dateLayout) != date {
		return "", 0, false
	}
	if len(body) == len(dateLayout) {
		return date, 0, true
	}
	if body[len(dateLayout)] != '.' {
		return "", 0, false
	}
	part, err := strconv.ParseUint(body[len(dateLayout)+1:], 10, 64)
	if err != nil || part == 0 || dailyName(date, part) != name {
		return "", 0, false
	}
	return date, part, true
}

func legacyFile(name string) bool {
	switch name {
	case "split-tunnel.log", "split-tunnel.log.1", "split-tunnel.log.2", "split-tunnel.log.3":
		return true
	}
	return false
}

// IsManagedFile recognizes only this application's daily and legacy log names.
func IsManagedFile(name string) bool {
	_, daily := dailyDate(name)
	return daily || legacyFile(name)
}

func (w *DailyWriter) cleanupExpired(now time.Time) error {
	today, _ := time.Parse(dateLayout, now.Format(dateLayout))
	cutoff := today.AddDate(0, 0, -(retentionDays - 1)).Format(dateLayout)
	var failures []error
	for _, dir := range []string{w.logDir, w.baseDir} {
		if err := validateDirectoryTree(dir); err != nil {
			failures = append(failures, err)
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			failures = append(failures, fmt.Errorf("scan logs in %s: %w", dir, err))
			continue
		}
		for _, entry := range entries {
			date, daily := dailyDate(entry.Name())
			if dir == w.logDir && !daily || dir == w.baseDir && !legacyFile(entry.Name()) {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			// Recheck without following links, and never recursively remove a directory.
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				failures = append(failures, fmt.Errorf("inspect log %s: %w", path, err))
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if dir == w.baseDir {
				// Mixed-date legacy logs expire seven days after their last update.
				date = info.ModTime().In(now.Location()).Format(dateLayout)
			}
			if date < cutoff {
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					failures = append(failures, fmt.Errorf("remove expired log %s: %w", path, err))
				}
			}
		}
	}
	return errors.Join(failures...)
}
