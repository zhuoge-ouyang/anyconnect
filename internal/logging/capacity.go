package logging

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const defaultCapacityWarningBytes int64 = 500 * 1024 * 1024

// CapacityWarning reports the owned log size and signals at most once per local
// day when it exceeds the warning threshold. It never deletes logs.
func (w *DailyWriter) CapacityWarning() (sizeBytes int64, exceeded bool, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, false, os.ErrClosed
	}
	var failures []error
	for _, dir := range []string{w.logDir, w.baseDir} {
		if err := validateDirectoryTree(dir); err != nil {
			failures = append(failures, err)
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			failures = append(failures, fmt.Errorf("scan log capacity in %s: %w", dir, err))
			continue
		}
		for _, entry := range entries {
			_, daily := dailyDate(entry.Name())
			if dir == w.logDir && !daily || dir == w.baseDir && !legacyFile(entry.Name()) {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				failures = append(failures, fmt.Errorf("inspect log capacity %s: %w", path, err))
				continue
			}
			if info.Mode().IsRegular() {
				sizeBytes += info.Size()
			}
		}
	}
	if err := errors.Join(failures...); err != nil {
		return sizeBytes, false, err
	}
	day := w.now().Format(dateLayout)
	if sizeBytes > w.capacityWarningBytes && day != w.capacityWarningDay {
		w.capacityWarningDay = day
		return sizeBytes, true, nil
	}
	return sizeBytes, false, nil
}
