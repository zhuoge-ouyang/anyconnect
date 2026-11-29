package logging

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata"
)

func dailyTestPath(baseDir string, date time.Time) string {
	return filepath.Join(baseDir, "logs", "split-tunnel-"+date.Format("2006-01-02")+".log")
}

func writeDailyTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func requireDailyTestContents(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s contents = %q, want %q", path, got, want)
	}
}

func TestDailyWriterRollsAtLocalMidnightAndAppendsOnRestart(t *testing.T) {
	baseDir := t.TempDir()
	zone := time.FixedZone("UTC+8", 8*60*60)
	now := time.Date(2024, 12, 31, 23, 59, 59, 0, zone)
	firstDay := now
	reportError := func(err error) { t.Errorf("unexpected reported error: %v", err) }
	w, err := newDailyWriter(baseDir, func() time.Time { return now }, reportError)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if n, err := w.Write([]byte("before midnight\n")); err != nil || n != len("before midnight\n") {
		t.Fatalf("Write() = (%d, %v)", n, err)
	}
	now = now.Add(time.Second)
	if _, err := w.Write([]byte("after midnight\n")); err != nil {
		t.Fatal(err)
	}
	if path, err := w.Path(); err != nil || path != dailyTestPath(baseDir, now) {
		t.Fatalf("Path() = (%q, %v), want local date path %q", path, err, dailyTestPath(baseDir, now))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	requireDailyTestContents(t, dailyTestPath(baseDir, firstDay), "before midnight\n")
	w, err = newDailyWriter(baseDir, func() time.Time { return now }, reportError)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("restarted\n")); err != nil {
		t.Fatal(err)
	}
	requireDailyTestContents(t, dailyTestPath(baseDir, now), "after midnight\nrestarted\n")

	now = now.AddDate(0, 0, 1)
	if path, err := w.Path(); err != nil || path != dailyTestPath(baseDir, now) {
		t.Fatalf("Path() did not roll to next day: (%q, %v)", path, err)
	}
	now = now.AddDate(0, 0, 1)
	if err := w.Maintain(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dailyTestPath(baseDir, now)); err != nil {
		t.Fatalf("Maintain() did not open current day's log: %v", err)
	}
}

func TestDailyWriterRetentionUsesSevenLocalCalendarDates(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	zone := time.FixedZone("UTC+8", 8*60*60)
	tests := []struct {
		name string
		now  time.Time
	}{
		{"local date differs from UTC", time.Date(2026, 10, 1, 0, 1, 0, 0, zone)},
		{"year boundary", time.Date(2025, 1, 3, 12, 0, 0, 0, zone)},
		{"leap day", time.Date(2024, 3, 6, 12, 0, 0, 0, zone)},
		{"daylight saving boundary", time.Date(2026, 3, 14, 0, 30, 0, 0, newYork)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			baseDir := t.TempDir()
			for daysAgo := 0; daysAgo <= 8; daysAgo++ {
				for _, part := range []uint64{0, 1, 10, 1000} {
					path := filepath.Join(baseDir, "logs", dailyName(tt.now.AddDate(0, 0, -daysAgo).Format(dateLayout), part))
					writeDailyTestFile(t, path, "existing\n")
					if daysAgo < 7 {
						ancient := tt.now.AddDate(-1, 0, 0)
						if err := os.Chtimes(path, ancient, ancient); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			w, err := newDailyWriter(baseDir, func() time.Time { return tt.now }, func(err error) {
				t.Errorf("unexpected reported error: %v", err)
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = w.Close() })
			if err := w.Maintain(); err != nil {
				t.Fatal(err)
			}
			for daysAgo := 0; daysAgo <= 8; daysAgo++ {
				for _, part := range []uint64{0, 1, 10, 1000} {
					path := filepath.Join(baseDir, "logs", dailyName(tt.now.AddDate(0, 0, -daysAgo).Format(dateLayout), part))
					_, err := os.Stat(path)
					if daysAgo < 7 && err != nil {
						t.Errorf("retained date %s is missing: %v", filepath.Base(path), err)
					}
					if daysAgo >= 7 && !errors.Is(err, os.ErrNotExist) {
						t.Errorf("expired date %s was not removed: %v", filepath.Base(path), err)
					}
				}
			}
		})
	}
}

func TestDailyWriterCleanupPreservesUnmanagedEntriesAndUsesLegacyModificationDate(t *testing.T) {
	baseDir := t.TempDir()
	now := time.Date(2026, 10, 1, 0, 10, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	old := now.AddDate(0, 0, -7)
	cutoff := time.Date(2026, 9, 25, 0, 1, 0, 0, now.Location())
	legacy := map[string]time.Time{
		"split-tunnel.log":   old,
		"split-tunnel.log.1": old,
		"split-tunnel.log.2": cutoff,
		"split-tunnel.log.3": now,
		"split-tunnel.log.4": old,
	}
	for name, modified := range legacy {
		path := filepath.Join(baseDir, name)
		writeDailyTestFile(t, path, name)
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	preserved := []string{
		"unrelated.log", "split-tunnel-2026-02-30.log", "split-tunnel-2026-9-01.log",
		"split-tunnel-2026-09-01.log.bak", "split-tunnel-2099-01-01.log",
		"split-tunnel-2026-09-01.000.log", "split-tunnel-2026-09-01.01.log",
		"split-tunnel-2026-09-01.0001.log", "split-tunnel-2026-09-01.0999.log",
		"split-tunnel-2026-09-01.001.log.bak", "split-tunnel-2026-02-30.001.log",
	}
	for _, name := range preserved {
		writeDailyTestFile(t, filepath.Join(baseDir, "logs", name), name)
	}
	directory := filepath.Join(baseDir, "logs", "split-tunnel-2020-01-01.log")
	if err := os.Mkdir(directory, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(baseDir, "logs", "split-tunnel-2020-01-02.log")
	victim := filepath.Join(baseDir, "keep-target.txt")
	writeDailyTestFile(t, victim, "keep")
	linkCreated := os.Symlink(victim, link) == nil
	if !linkCreated {
		t.Log("symbolic link creation unavailable; other cleanup boundaries still tested")
	}
	w, err := newDailyWriter(baseDir, func() time.Time { return now }, func(err error) {
		t.Errorf("unexpected reported error: %v", err)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if err := w.Maintain(); err != nil {
		t.Fatal(err)
	}
	for name := range legacy {
		_, err := os.Stat(filepath.Join(baseDir, name))
		if name == "split-tunnel.log" || name == "split-tunnel.log.1" {
			if !errors.Is(err, os.ErrNotExist) {
				t.Errorf("expired legacy log %s was not removed: %v", name, err)
			}
		} else if err != nil {
			t.Errorf("retained legacy or unmanaged file %s is missing: %v", name, err)
		}
	}
	for _, name := range preserved {
		requireDailyTestContents(t, filepath.Join(baseDir, "logs", name), name)
	}
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		t.Fatalf("managed-name directory was changed: %v", err)
	}
	if linkCreated {
		if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("managed-name symbolic link was changed: %v", err)
		}
	}
	requireDailyTestContents(t, victim, "keep")
}

func TestDailyWriterRolloverOpenFailureDoesNotWriteToPreviousDay(t *testing.T) {
	baseDir := t.TempDir()
	now := time.Date(2026, 10, 1, 23, 59, 0, 0, time.UTC)
	previous := now
	var reported []error
	w, err := newDailyWriter(baseDir, func() time.Time { return now }, func(err error) {
		reported = append(reported, err)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if _, err := w.Write([]byte("original\n")); err != nil {
		t.Fatal(err)
	}
	now = now.AddDate(0, 0, 1)
	if err := os.Mkdir(dailyTestPath(baseDir, now), 0755); err != nil {
		t.Fatal(err)
	}
	if n, err := w.Write([]byte("must not reach yesterday\n")); err == nil || n != 0 {
		t.Fatalf("blocked rollover Write() = (%d, %v), want (0, error)", n, err)
	}
	if _, err := w.Path(); err == nil {
		t.Fatal("Path() hid blocked rollover")
	}
	if err := w.Maintain(); err == nil {
		t.Fatal("Maintain() hid blocked rollover")
	}
	if len(reported) == 0 {
		t.Fatal("blocked rollover was not reported")
	}
	requireDailyTestContents(t, dailyTestPath(baseDir, previous), "original\n")
	if err := os.Remove(dailyTestPath(baseDir, now)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("recovered\n")); err != nil {
		t.Fatalf("Write() did not recover after current log became available: %v", err)
	}
	requireDailyTestContents(t, dailyTestPath(baseDir, now), "recovered\n")
	requireDailyTestContents(t, dailyTestPath(baseDir, previous), "original\n")
}

func TestDailyWriterCleanupFailureReportsAndStillWrites(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("an open Windows file deterministically rejects deletion")
	}
	baseDir := t.TempDir()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	oldPath := dailyTestPath(baseDir, now.AddDate(0, 0, -7))
	writeDailyTestFile(t, oldPath, "old\n")
	locked, err := os.Open(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = locked.Close() })
	var reported []error
	w, err := newDailyWriter(baseDir, func() time.Time { return now }, func(err error) {
		reported = append(reported, err)
	})
	if err != nil {
		t.Fatalf("cleanup failure prevented opening current log: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if n, err := w.Write([]byte("current\n")); err != nil || n != len("current\n") {
		t.Fatalf("cleanup failure prevented writing: (%d, %v)", n, err)
	}
	if len(reported) == 0 {
		t.Fatal("cleanup failure was not reported")
	}
	requireDailyTestContents(t, dailyTestPath(baseDir, now), "current\n")
	requireDailyTestContents(t, oldPath, "old\n")
	if err := locked.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Maintain(); err != nil {
		t.Fatalf("same-day Maintain() did not retry cleanup: %v", err)
	}
	if _, err := os.Stat(oldPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("same-day Maintain() left unlocked expired log: %v", err)
	}
}

func TestDailyWriterRejectsLinkedDirectoriesWithoutTouchingOutsideLogs(t *testing.T) {
	for _, location := range []string{"base directory", "base ancestor", "logs directory"} {
		t.Run(location, func(t *testing.T) {
			workspace := t.TempDir()
			outside := t.TempDir()
			now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
			var baseDir, actualBase, actualLogs, link, target string
			switch location {
			case "base directory":
				baseDir = filepath.Join(workspace, "base")
				actualBase = outside
				actualLogs = filepath.Join(actualBase, "logs")
				link, target = baseDir, actualBase
			case "base ancestor":
				link, target = filepath.Join(workspace, "ancestor"), outside
				baseDir = filepath.Join(link, "base")
				actualBase = filepath.Join(outside, "base")
				actualLogs = filepath.Join(actualBase, "logs")
			case "logs directory":
				baseDir = filepath.Join(workspace, "base")
				actualBase = baseDir
				actualLogs = filepath.Join(outside, "logs")
				link, target = filepath.Join(baseDir, "logs"), actualLogs
			}
			old := now.AddDate(0, 0, -7)
			oldDaily := filepath.Join(actualLogs, "split-tunnel-"+old.Format("2006-01-02")+".log")
			oldLegacy := filepath.Join(actualBase, "split-tunnel.log")
			writeDailyTestFile(t, oldDaily, "outside daily\n")
			writeDailyTestFile(t, oldLegacy, "legacy\n")
			if err := os.Chtimes(oldLegacy, old, old); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS == "windows" {
				output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
				if err != nil {
					t.Fatalf("create isolated directory junction: %v; %s", err, output)
				}
			} else if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			w, err := newDailyWriter(baseDir, func() time.Time { return now }, nil)
			if w != nil {
				_ = w.Close()
			}
			if w != nil || err == nil {
				t.Errorf("newDailyWriter() with linked %s = (%v, %v), want (nil, error)", location, w, err)
			}
			requireDailyTestContents(t, oldDaily, "outside daily\n")
			requireDailyTestContents(t, oldLegacy, "legacy\n")
			current := filepath.Join(actualLogs, "split-tunnel-"+now.Format("2006-01-02")+".log")
			if _, err := os.Stat(current); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("constructor touched today's log through linked directory: %v", err)
			}
		})
	}
}

func TestDailyWriterInitialOpenFailureIsReturned(t *testing.T) {
	baseDir := t.TempDir()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if err := os.MkdirAll(dailyTestPath(baseDir, now), 0755); err != nil {
		t.Fatal(err)
	}
	w, err := newDailyWriter(baseDir, func() time.Time { return now }, nil)
	if w != nil || err == nil {
		t.Fatalf("newDailyWriter() = (%v, %v), want (nil, error)", w, err)
	}
}

func TestDailyWriterConcurrentWritesAndClosedState(t *testing.T) {
	baseDir := t.TempDir()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	w, err := newDailyWriter(baseDir, func() time.Time { return now }, func(err error) {
		t.Errorf("unexpected reported error: %v", err)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	const workers, writes = 16, 32
	w.maxFileBytes = 64
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for entry := 0; entry < writes; entry++ {
				line := fmt.Sprintf("%d:%d\n", worker, entry)
				if n, err := w.Write([]byte(line)); err != nil || n != len(line) {
					t.Errorf("concurrent Write() = (%d, %v)", n, err)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(baseDir, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]int)
	if len(entries) <= 10 {
		t.Fatalf("concurrent writes created only %d parts, want more than 10", len(entries))
	}
	for _, entry := range entries {
		path := filepath.Join(baseDir, "logs", entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) > int(w.maxFileBytes) || !strings.HasSuffix(string(data), "\n") {
			t.Errorf("part %s exceeded limit or ended with a partial record", entry.Name())
		}
		for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			seen[line]++
		}
	}
	for worker := 0; worker < workers; worker++ {
		for entry := 0; entry < writes; entry++ {
			line := fmt.Sprintf("%d:%d", worker, entry)
			if seen[line] != 1 {
				t.Errorf("line %q count = %d, want 1", line, seen[line])
			}
		}
	}
	if len(seen) != workers*writes {
		t.Errorf("unique line count = %d, want %d", len(seen), workers*writes)
	}
	if _, err := w.Write([]byte("closed")); !errors.Is(err, os.ErrClosed) {
		t.Errorf("Write() after Close() error = %v, want os.ErrClosed", err)
	}
	if _, err := w.Path(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("Path() after Close() error = %v, want os.ErrClosed", err)
	}
	if err := w.Maintain(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("Maintain() after Close() error = %v, want os.ErrClosed", err)
	}
	if err := w.Close(); err != nil {
		t.Errorf("repeated Close() error = %v", err)
	}
}

func TestIsManagedFile(t *testing.T) {
	valid := []string{
		"split-tunnel-2024-02-29.log", "split-tunnel-2026-10-01.log",
		"split-tunnel-2026-10-01.001.log", "split-tunnel-2026-10-01.010.log",
		"split-tunnel-2026-10-01.999.log", "split-tunnel-2026-10-01.1000.log",
		"split-tunnel.log", "split-tunnel.log.1", "split-tunnel.log.2", "split-tunnel.log.3",
	}
	invalid := []string{
		"split-tunnel-2026-02-29.log", "split-tunnel-2026-02-30.log", "split-tunnel-2026-9-01.log",
		"split-tunnel-2026-10-01.log.bak", "other-2026-10-01.log", "SPLIT-TUNNEL-2026-10-01.log",
		"split-tunnel.log.0", "split-tunnel.log.4", "split-tunnel.log.01", "../split-tunnel-2026-10-01.log",
		"split-tunnel-2026-10-01.000.log", "split-tunnel-2026-10-01.01.log",
		"split-tunnel-2026-10-01.0001.log", "split-tunnel-2026-10-01.0999.log",
		"split-tunnel-2026-10-01.-01.log", "split-tunnel-2026-10-01.+01.log",
		"split-tunnel-2026-10-01.abc.log", "split-tunnel-2026-10-01.001.log.bak",
		"split-tunnel-2026-02-29.001.log", "split-tunnel-2026-10-01.18446744073709551616.log",
	}
	for _, name := range valid {
		if !IsManagedFile(name) {
			t.Errorf("IsManagedFile(%q) = false", name)
		}
	}
	for _, name := range invalid {
		if IsManagedFile(name) {
			t.Errorf("IsManagedFile(%q) = true", name)
		}
	}
}

func TestDailyWriterSplitsBeforeWholeRecordAndKeepsFullPathUntilWrite(t *testing.T) {
	baseDir := t.TempDir()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	w, err := newDailyWriter(baseDir, func() time.Time { return now }, func(err error) {
		t.Errorf("unexpected reported error: %v", err)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if w.maxFileBytes != 20*1024*1024 {
		t.Fatalf("default part limit = %d, want 20 MiB", w.maxFileBytes)
	}
	w.maxFileBytes = 10
	for _, record := range []string{"123456", "7890"} {
		if n, err := w.Write([]byte(record)); err != nil || n != len(record) {
			t.Fatalf("Write(%q) = (%d, %v)", record, n, err)
		}
	}
	if _, err := w.Write(nil); err != nil {
		t.Fatal(err)
	}
	if path, err := w.Path(); err != nil || path != dailyTestPath(baseDir, now) {
		t.Fatalf("full part Path() = (%q, %v), want original part", path, err)
	}
	if err := w.Maintain(); err != nil {
		t.Fatal(err)
	}
	for _, record := range []string{"AB", "CDEFGHI", "JK"} {
		if n, err := w.Write([]byte(record)); err != nil || n != len(record) {
			t.Fatalf("Write(%q) = (%d, %v)", record, n, err)
		}
	}
	requireDailyTestContents(t, dailyTestPath(baseDir, now), "1234567890")
	requireDailyTestContents(t, filepath.Join(baseDir, "logs", "split-tunnel-2026-10-01.001.log"), "ABCDEFGHI")
	lastPath := filepath.Join(baseDir, "logs", "split-tunnel-2026-10-01.002.log")
	requireDailyTestContents(t, lastPath, "JK")
	if path, err := w.Path(); err != nil || path != lastPath {
		t.Fatalf("Path() = (%q, %v), want latest part %q", path, err, lastPath)
	}
}

func TestDailyWriterRestartAppendsHighestNumericPartAndAdvancesFullPart(t *testing.T) {
	baseDir := t.TempDir()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for _, part := range []uint64{0, 1, 9, 10, 999} {
		writeDailyTestFile(t, filepath.Join(baseDir, "logs", dailyName(now.Format(dateLayout), part)), "older")
	}
	latest := filepath.Join(baseDir, "logs", "split-tunnel-2026-10-01.1000.log")
	writeDailyTestFile(t, latest, "latest")
	unknown := filepath.Join(baseDir, "logs", "split-tunnel-2026-10-01.01000.log")
	writeDailyTestFile(t, unknown, "unknown")
	reportError := func(err error) { t.Errorf("unexpected reported error: %v", err) }
	w, err := newDailyWriter(baseDir, func() time.Time { return now }, reportError)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	w.maxFileBytes = 8
	if path, err := w.Path(); err != nil || path != latest {
		t.Fatalf("restart Path() = (%q, %v), want numeric maximum %q", path, err, latest)
	}
	if _, err := w.Write([]byte("++")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	w, err = newDailyWriter(baseDir, func() time.Time { return now }, reportError)
	if err != nil {
		t.Fatal(err)
	}
	w.maxFileBytes = 8
	if path, err := w.Path(); err != nil || path != latest {
		t.Fatalf("full part restart Path() = (%q, %v), want %q", path, err, latest)
	}
	if _, err := w.Write([]byte("next")); err != nil {
		t.Fatal(err)
	}
	requireDailyTestContents(t, latest, "latest++")
	requireDailyTestContents(t, filepath.Join(baseDir, "logs", "split-tunnel-2026-10-01.1001.log"), "next")
	for _, part := range []uint64{0, 1, 9, 10, 999} {
		requireDailyTestContents(t, filepath.Join(baseDir, "logs", dailyName(now.Format(dateLayout), part)), "older")
	}
	requireDailyTestContents(t, unknown, "unknown")
}

func TestDailyWriterResetsPartNumberAtMidnight(t *testing.T) {
	baseDir := t.TempDir()
	now := time.Date(2026, 10, 1, 23, 59, 59, 0, time.FixedZone("UTC+8", 8*60*60))
	previousPath := filepath.Join(baseDir, "logs", "split-tunnel-2026-10-01.010.log")
	writeDailyTestFile(t, previousPath, "previous")
	w, err := newDailyWriter(baseDir, func() time.Time { return now }, func(err error) {
		t.Errorf("unexpected reported error: %v", err)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	w.maxFileBytes = 8
	if _, err := w.Write([]byte("old\n")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if _, err := w.Write([]byte("new\n")); err != nil {
		t.Fatal(err)
	}
	if path, err := w.Path(); err != nil || path != dailyTestPath(baseDir, now) {
		t.Fatalf("midnight Path() = (%q, %v), want new day's first part", path, err)
	}
	requireDailyTestContents(t, previousPath, "previous")
	requireDailyTestContents(t, filepath.Join(baseDir, "logs", "split-tunnel-2026-10-01.011.log"), "old\n")
	requireDailyTestContents(t, dailyTestPath(baseDir, now), "new\n")
}

func TestDailyWriterPartOpenFailureDoesNotAppendPreviousPart(t *testing.T) {
	for _, obstruction := range []string{"directory", "symbolic link"} {
		t.Run(obstruction, func(t *testing.T) {
			baseDir := t.TempDir()
			now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
			var reported []error
			w, err := newDailyWriter(baseDir, func() time.Time { return now }, func(err error) {
				reported = append(reported, err)
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = w.Close() })
			w.maxFileBytes = 8
			if _, err := w.Write([]byte("original")); err != nil {
				t.Fatal(err)
			}
			blocked := filepath.Join(baseDir, "logs", "split-tunnel-2026-10-01.001.log")
			victim := filepath.Join(t.TempDir(), "outside.log")
			writeDailyTestFile(t, victim, "untouched")
			if obstruction == "directory" {
				if err := os.Mkdir(blocked, 0755); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink(victim, blocked); err != nil {
				t.Skipf("symbolic link creation unavailable: %v", err)
			}
			if n, err := w.Write([]byte("blocked")); n != 0 || err == nil {
				t.Fatalf("blocked part Write() = (%d, %v), want (0, error)", n, err)
			}
			if len(reported) == 0 {
				t.Fatal("part open failure was not reported")
			}
			requireDailyTestContents(t, dailyTestPath(baseDir, now), "original")
			requireDailyTestContents(t, victim, "untouched")
			if err := os.Remove(blocked); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte("new")); err != nil {
				t.Fatalf("Write() did not recover after removing obstruction: %v", err)
			}
			requireDailyTestContents(t, dailyTestPath(baseDir, now), "original")
			requireDailyTestContents(t, blocked, "new")
		})
	}
}

func TestDailyWriterRestartRejectsNonRegularKnownPart(t *testing.T) {
	baseDir := t.TempDir()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	writeDailyTestFile(t, dailyTestPath(baseDir, now), "first")
	blocked := filepath.Join(baseDir, "logs", "split-tunnel-2026-10-01.010.log")
	if err := os.Mkdir(blocked, 0755); err != nil {
		t.Fatal(err)
	}
	w, err := newDailyWriter(baseDir, func() time.Time { return now }, nil)
	if w != nil {
		_ = w.Close()
	}
	if w != nil || err == nil {
		t.Fatalf("newDailyWriter() with known part directory = (%v, %v), want (nil, error)", w, err)
	}
	requireDailyTestContents(t, dailyTestPath(baseDir, now), "first")
}

func TestDailyWriterPreservesAndReportsOversizedRecords(t *testing.T) {
	for _, preceding := range []string{"", "old\n"} {
		t.Run(fmt.Sprintf("preceding bytes %d", len(preceding)), func(t *testing.T) {
			baseDir := t.TempDir()
			now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
			var reported []error
			w, err := newDailyWriter(baseDir, func() time.Time { return now }, func(err error) {
				reported = append(reported, err)
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = w.Close() })
			w.maxFileBytes = 8
			if _, err := w.Write([]byte(preceding)); err != nil {
				t.Fatal(err)
			}
			record := "very large record\n"
			if n, err := w.Write([]byte(record)); err != nil || n != len(record) {
				t.Fatalf("oversized Write() = (%d, %v), want complete successful record", n, err)
			}
			if len(reported) != 1 || !strings.Contains(reported[0].Error(), "18 bytes") || !strings.Contains(reported[0].Error(), "8 bytes") {
				t.Fatalf("oversized record reports = %v, want one warning with record and limit sizes", reported)
			}
			part := uint64(0)
			if preceding != "" {
				part = 1
				requireDailyTestContents(t, dailyTestPath(baseDir, now), preceding)
			}
			requireDailyTestContents(t, filepath.Join(baseDir, "logs", dailyName(now.Format(dateLayout), part)), record)
			if _, err := w.Write([]byte("next\n")); err != nil {
				t.Fatal(err)
			}
			requireDailyTestContents(t, filepath.Join(baseDir, "logs", dailyName(now.Format(dateLayout), part+1)), "next\n")
			if len(reported) != 1 {
				t.Fatalf("normal record after oversized one caused unexpected reports: %v", reported)
			}
		})
	}
}
