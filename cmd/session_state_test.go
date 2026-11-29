package main

import (
	"strconv"
	"sync"
	"testing"

	"github.com/user/anyconnect-split/internal/ui"
)

func TestConnectionRuntimeKeepsOneGeneration(t *testing.T) {
	var runtime connectionRuntime
	runtime.Set(ui.Site{Name: "0"}, "0", "0")
	var workers sync.WaitGroup
	for n := range 12 {
		workers.Go(func() {
			for i := range 100 {
				value := strconv.Itoa(n*100 + i)
				runtime.Set(ui.Site{Name: value}, value, value)
				got := runtime.Snapshot()
				if got.Site.Name != got.Username || got.Username != got.Password {
					t.Error("mixed connection generations")
					return
				}
			}
		})
	}
	workers.Wait()
}
