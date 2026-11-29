package tun

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

func TestBackendLogRedactionPreservesInternalObserver(t *testing.T) {
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	observed := ""
	logPipeWithObserver("fixture", strings.NewReader("Authorization: Bearer fake-header-seed\nnormal stage ready\n"), func(line string) {
		if strings.HasPrefix(line, "Authorization:") {
			observed = line
		}
	})
	if !strings.Contains(observed, "fake-header-seed") {
		t.Fatal("redaction broke internal state observer")
	}
	if strings.Contains(output.String(), "fake-header-seed") || !strings.Contains(output.String(), "normal stage ready") {
		t.Fatal("persistent log must redact sensitive output and preserve stage information")
	}
	if strings.Contains(RedactArgs([]string{"--user=fake-user-seed", "--passwd-on-stdin", "vpn.invalid"}), "fake-user-seed") {
		t.Fatal("command logged username")
	}
}
