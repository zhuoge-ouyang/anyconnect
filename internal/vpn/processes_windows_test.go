package vpn

import (
	"context"
	"errors"
	"testing"
)

func TestCiscoConflictProcessScope(t *testing.T) {
	modern := `C:\Program Files (x86)\Cisco\Cisco Secure Client\vpncli.exe`
	legacy := `C:\Program Files (x86)\Cisco\Cisco AnyConnect Secure Mobility Client\vpncli.exe`
	tests := []struct {
		name    string
		cli     string
		process string
		path    string
		want    bool
	}{
		{"modern UI child", modern, "csc_ui.exe", `C:\Program Files (x86)\Cisco\Cisco Secure Client\UI\csc_ui.exe`, true},
		{"legacy UI same root", legacy, "vpnui.exe", `C:\Program Files (x86)\Cisco\Cisco AnyConnect Secure Mobility Client\vpnui.exe`, true},
		{"CLI same root", modern, "vpncli.exe", modern, true},
		{"case insensitive", modern, "CSC_UI.EXE", `c:\program files (x86)\cisco\cisco secure client\ui\CSC_UI.EXE`, true},
		{"unrelated same name", modern, "csc_ui.exe", `D:\Other\UI\csc_ui.exe`, false},
		{"different Cisco installation", modern, "vpncli.exe", legacy, false},
		{"prefix sibling is not same root", modern, "csc_ui.exe", `C:\Program Files (x86)\Cisco\Cisco Secure Client Other\UI\csc_ui.exe`, false},
		{"unexpected subdirectory", modern, "csc_ui.exe", `C:\Program Files (x86)\Cisco\Cisco Secure Client\Other\UI\csc_ui.exe`, false},
		{"modern UI not at root", modern, "csc_ui.exe", `C:\Program Files (x86)\Cisco\Cisco Secure Client\csc_ui.exe`, false},
		{"agent is never terminated", modern, "csc_vpnagent.exe", `C:\Program Files (x86)\Cisco\Cisco Secure Client\csc_vpnagent.exe`, false},
		{"name and executable disagree", modern, "vpnui.exe", modern, false},
		{"relative executable rejected", modern, "vpncli.exe", `vpncli.exe`, false},
		{"empty CLI rejected", "", "vpncli.exe", modern, false},
		{"modern UI not assumed for legacy", legacy, "csc_ui.exe", `C:\Program Files (x86)\Cisco\Cisco AnyConnect Secure Mobility Client\UI\csc_ui.exe`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isCiscoConflictProcess(tt.cli, tt.process, tt.path); got != tt.want {
				t.Fatalf("isCiscoConflictProcess() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCanceledCiscoProcessCleanupDoesNotInspectProcesses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := killConflictingProcessesContext(ctx, `C:\Cisco\Cisco Secure Client\vpncli.exe`)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}
