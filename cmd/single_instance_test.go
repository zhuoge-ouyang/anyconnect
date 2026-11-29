package main

import (
	"os"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestInstanceMutexExistsDetectsRunningInstance(t *testing.T) {
	name := `Local\SplitTunnelTestMutex` + strconv.Itoa(os.Getpid())
	if instanceMutexExists(name) {
		t.Fatalf("instanceMutexExists(%q) = true before the mutex was created", name)
	}

	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateMutex(nil, false, ptr)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)

	if !instanceMutexExists(name) {
		t.Fatalf("instanceMutexExists(%q) = false while the mutex is held", name)
	}
}

func TestActivationRequestRoundTrip(t *testing.T) {
	activationRequestDir = t.TempDir()
	t.Cleanup(func() { activationRequestDir = "" })

	path, err := activationRequestPath()
	if err != nil {
		t.Fatal(err)
	}
	baseline := readActivationRequest()
	if baseline != "" {
		t.Fatalf("baseline = %q, want empty for a fresh directory", baseline)
	}
	if _, triggered := pollActivationRequest(path, baseline); triggered {
		t.Fatal("pollActivationRequest triggered without any request file")
	}

	if err := requestDashboardActivation(); err != nil {
		t.Fatal(err)
	}
	current, triggered := pollActivationRequest(path, baseline)
	if !triggered {
		t.Fatal("pollActivationRequest did not notice the activation request")
	}
	if current == baseline {
		t.Fatalf("request content %q did not change", current)
	}
	if _, again := pollActivationRequest(path, current); again {
		t.Fatal("the same request triggered activation twice")
	}
}

func TestStaleActivationRequestIsIgnored(t *testing.T) {
	activationRequestDir = t.TempDir()
	t.Cleanup(func() { activationRequestDir = "" })

	if err := requestDashboardActivation(); err != nil {
		t.Fatal(err)
	}
	// 第二次启动时把已有文件内容当作基线，不应再触发一次。
	baseline := readActivationRequest()
	path, err := activationRequestPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, triggered := pollActivationRequest(path, baseline); triggered {
		t.Fatal("a request left over from a previous run triggered the dashboard")
	}
}

func TestWatchDashboardActivationCallsBackOnRequest(t *testing.T) {
	activationRequestDir = t.TempDir()
	previousInterval := activationPollInterval
	activationPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		activationRequestDir = ""
		activationPollInterval = previousInterval
	})

	calls := make(chan struct{}, 4)
	watchDashboardActivation("", func() { calls <- struct{}{} })

	if err := requestDashboardActivation(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-calls:
	case <-time.After(3 * time.Second):
		t.Fatal("watcher did not call back after an activation request")
	}
	select {
	case <-calls:
		t.Fatal("watcher called back twice for a single request")
	case <-time.After(100 * time.Millisecond):
	}
}
