package logging

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCapacityWarningCountsOnlyOwnedFilesAndNotifiesOncePerDay(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 10, 1, 23, 59, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	w, err := newDailyWriter(root, func() time.Time { return now }, func(err error) { t.Errorf("unexpected error: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	w.capacityWarningBytes = 12
	for _, name := range []string{"split-tunnel.log.1", "logs/split-tunnel-2026-10-01.log", "logs/split-tunnel-2026-10-01.001.log"} {
		writeDailyTestFile(t, filepath.Join(root, name), "1234")
	}
	for _, name := range []string{"split-tunnel.log.4", "split-tunnel-2026-10-01.log", "logs/notes.txt", "logs/split-tunnel-2026-10-01.000.log", "logs/split-tunnel-2026-02-30.001.log", "logs/nested/split-tunnel-2026-10-01.002.log"} {
		writeDailyTestFile(t, filepath.Join(root, name), "unmanaged content must not be counted")
	}
	if err := os.Mkdir(filepath.Join(root, "logs", "split-tunnel-2026-10-01.003.log"), 0755); err != nil {
		t.Fatal(err)
	}
	if size, exceeded, err := w.CapacityWarning(); err != nil || exceeded || size != 12 {
		t.Fatalf("at threshold: (%d, %v, %v), want (12, false, nil)", size, exceeded, err)
	}
	writeDailyTestFile(t, filepath.Join(root, "logs", "split-tunnel-2026-10-01.001.log"), "12345")
	if size, exceeded, err := w.CapacityWarning(); err != nil || !exceeded || size != 13 {
		t.Fatalf("first warning: (%d, %v, %v), want (13, true, nil)", size, exceeded, err)
	}
	if _, exceeded, err := w.CapacityWarning(); err != nil || exceeded {
		t.Fatalf("duplicate warning: (%v, %v), want (false, nil)", exceeded, err)
	}
	now = now.Add(time.Minute)
	if _, exceeded, err := w.CapacityWarning(); err != nil || !exceeded {
		t.Fatalf("next local day: (%v, %v), want (true, nil)", exceeded, err)
	}
	// A warning must retain recent files and their full contents.
	requireDailyTestContents(t, filepath.Join(root, "logs", "split-tunnel-2026-10-01.001.log"), "12345")
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, exceeded, err := w.CapacityWarning(); !errors.Is(err, os.ErrClosed) || exceeded {
		t.Fatalf("closed warning: (%v, %v), want (false, ErrClosed)", exceeded, err)
	}
}

func TestCapacityWarningScanFailureDoesNotConsumeDailyNotice(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	w, err := newDailyWriter(root, func() time.Time { return now }, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	w.capacityWarningBytes = 1
	if _, err := w.Write([]byte("test\n")); err != nil {
		t.Fatal(err)
	}
	ownedLogDir := w.logDir
	w.logDir = filepath.Join(root, "missing")
	if _, exceeded, err := w.CapacityWarning(); err == nil || exceeded {
		t.Fatalf("scan failure: (%v, %v), want (false, error)", exceeded, err)
	}
	w.logDir = ownedLogDir
	if _, exceeded, err := w.CapacityWarning(); err != nil || !exceeded {
		t.Fatalf("after scan recovery: (%v, %v), want (true, nil)", exceeded, err)
	}
}
