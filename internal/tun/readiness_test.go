package tun

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Execute the real generated JScript in Windows' engine, but replace all COM,
// filesystem and network-command objects. No real route or adapter is modified.
func TestOpenConnectScriptPublishesReadinessOnlyAfterConfiguration(t *testing.T) {
	for _, scenario := range []string{"success", "netsh-fallback", "address-error", "route-error", "state-error"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			s := &Session{scriptPath: filepath.Join(dir, "openconnect-lite.js")}
			if err := s.writeOpenConnectScript(); err != nil {
				t.Fatal(err)
			}
			harness := filepath.Join(dir, "script-harness.js")
			if err := os.WriteFile(harness, []byte(scriptReadinessHarness), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, filepath.Join(os.Getenv("SystemRoot"), "System32", "cscript.exe"), "//NoLogo", "//E:JScript", harness, s.scriptPath, scenario)
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("isolated JScript harness: %v\n%s", err, output)
			}
			values := map[string]string{}
			for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
				parts := strings.SplitN(strings.TrimSpace(line), "=", 2)
				if len(parts) == 2 {
					values[parts[0]] = parts[1]
				}
			}
			if scenario == "success" || scenario == "netsh-fallback" {
				if values["quit"] != "0" || values["ready"] != "true" || values["readyAt"] != values["commands"] {
					t.Fatalf("readiness published before configuration finished: %s", output)
				}
				if values["routeBeforeAddress"] != "true" {
					t.Fatalf("VPN transport route must be protected before changing its default gateway: %s", output)
				}
				const wantNetsh = "netsh interface ipv4 add route prefix=203.0.113.10/32 interface=16 nexthop=192.0.2.1 metric=1 store=active"
				if values["netshCommand"] != wantNetsh {
					t.Fatalf("fast path must try netsh with the exact route tuple first: %q", values["netshCommand"])
				}
			}
			if scenario == "success" {
				// 快速路径：netsh 成功就不再启动 PowerShell，并写下与路由完全一致的回执。
				if values["routeCommand"] != "" {
					t.Fatalf("PowerShell must not run when netsh created the route: %s", values["routeCommand"])
				}
				var ownership transportRouteOwnership
				if err := json.Unmarshal([]byte(values["receipt"]), &ownership); err != nil || ownership.validate() != nil {
					t.Fatalf("netsh fast path wrote an invalid ownership receipt: %q %v", values["receipt"], err)
				}
				if ownership != (transportRouteOwnership{DestinationPrefix: "203.0.113.10/32", InterfaceIndex: 16, NextHop: "192.0.2.1"}) {
					t.Fatalf("receipt %+v does not match the route netsh created", ownership)
				}
			} else if scenario == "netsh-fallback" {
				// netsh 失败（例如同一条路由已存在）：退回精确的 PowerShell 路径，
				// 由它判断归属；JScript 自己不能写回执。
				if values["receipt"] != "" {
					t.Fatalf("a route netsh did not create must not get a receipt from JScript: %q", values["receipt"])
				}
				testVPNTransportRoute(t, values["routeCommand"])
			} else if values["quit"] == "0" || values["ready"] != "false" || values["error"] != "true" {
				t.Fatalf("configuration failure accepted as ready: %s", output)
			}
		})
	}
}

func TestVPNReadinessDoesNotAcceptAdapterWithoutScriptCompletion(t *testing.T) {
	s := &Session{opts: Options{VPNInterfaceName: "stale-adapter"}, statePath: filepath.Join(t.TempDir(), "state.txt"), openConnectCmd: &exec.Cmd{}}
	if name, err := s.waitForVPNInterface(context.Background(), "local", 20*time.Millisecond); err == nil {
		t.Fatalf("accepted %q before the current script completed", name)
	}
}

func TestVPNReadinessReportsConfigurationError(t *testing.T) {
	s := &Session{statePath: filepath.Join(t.TempDir(), "state.txt"), openConnectCmd: &exec.Cmd{}}
	if err := os.WriteFile(s.statePath+".error", []byte("configure VPN IPv4 failed (exit 7)"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.waitForVPNInterface(context.Background(), "local", 20*time.Millisecond); err == nil || !strings.Contains(err.Error(), "configure VPN IPv4 failed") {
		t.Fatalf("configuration error lost: %v", err)
	}
}

func TestSingBoxReadinessRequiresInterface(t *testing.T) {
	s := &Session{opts: Options{InterfaceName: "missing-test-" + strconv.FormatInt(time.Now().UnixNano(), 10)}, singBoxCmd: &exec.Cmd{}}
	if err := s.waitForSingBox(20 * time.Millisecond); err == nil {
		t.Fatal("process alone was incorrectly accepted as a ready TUN")
	}
}

const scriptReadinessHarness = `
var real = WScript;
var sourceFile = real.CreateObject("Scripting.FileSystemObject").OpenTextFile(real.Arguments(0), 1);
var source = sourceFile.ReadAll(); sourceFile.Close();
var scenario = String(real.Arguments(1));
var vars = {reason:"connect",TUNIDX:"26",TUNDEV:"fixture-vpn",INTERNAL_IP4_ADDRESS:"10.0.0.2",INTERNAL_IP4_NETMASK:"255.255.255.255",INTERNAL_IP4_MTU:"1360",VPNGATEWAY:"203.0.113.10",ANYCONNECT_SPLIT_LOCAL_GATEWAY:"192.0.2.1",ANYCONNECT_SPLIT_LOCAL_INTERFACE:"16",ANYCONNECT_SPLIT_STATE_FILE:"state.txt"};
var files = {}, count = 0, readyAt = -1, routeAt = -1, addressAt = -1, quit = 0, routeCommand = "", netshCommand = "";
var fs = {
    FileExists:function(path){return typeof files[path] !== "undefined";},
    DeleteFile:function(path){delete files[path];},
    MoveFile:function(from,to){files[to]=files[from];delete files[from];if(to=="state.txt")readyAt=count;},
    OpenTextFile:function(path,mode,create){
        if(scenario=="state-error" && path.indexOf(".error")==-1)throw new Error("state write denied");
        return {WriteLine:function(value){files[path]=value;if(path=="state.txt")readyAt=count;},Write:function(value){files[path]=value;},Close:function(){}};
    }
};
var shell = {
    Environment:function(scope){return function(name){return vars[name] || "";};},
    Run:function(command,style,wait){
        count++;
        if(command.indexOf("ipv4 add route")>=0){routeAt=count;netshCommand=command;if(scenario=="route-error"||scenario=="netsh-fallback")return 1;return 0;}
        if(command.indexOf("New-NetRoute")>=0){if(routeAt<0)routeAt=count;routeCommand=command;if(scenario=="route-error")return 7;}
        if(command.indexOf("set address")>=0){addressAt=count;if(scenario=="address-error")return 7;}
        return 0;
    }
};
var fake = {
    CreateObject:function(name){if(name=="WScript.Shell")return shell;if(name=="Scripting.FileSystemObject")return fs;throw new Error("Unexpected COM object");},
    Echo:function(message){},
    Quit:function(code){throw {testQuit:true,code:code};}
};
try {new Function("WScript",source)(fake);}catch(error){if(error.testQuit)quit=error.code;else {real.Echo("Unhandled: "+error.message);real.Quit(2);}}
real.Echo("quit="+quit);
real.Echo("ready="+(typeof files["state.txt"]!=="undefined"));
real.Echo("error="+(typeof files["state.txt.error"]!=="undefined"));
real.Echo("readyAt="+readyAt);
real.Echo("commands="+count);
real.Echo("routeBeforeAddress="+(routeAt>0 && routeAt<addressAt));
real.Echo("routeCommand="+routeCommand);
real.Echo("netshCommand="+netshCommand);
real.Echo("receipt="+(typeof files["state.txt.transport"]!=="undefined"?files["state.txt.transport"]:""));
`

// Exercise the exact PowerShell generated by JScript with cmdlet mocks, never
// with the real network cmdlets. Verify idempotence, adapter binding and errors.
func testVPNTransportRoute(t *testing.T, command string) {
	t.Helper()
	const prefix = `powershell.exe -NoProfile -NonInteractive -Command "`
	if !strings.HasPrefix(command, prefix) || !strings.HasSuffix(command, `"`) {
		t.Fatalf("unexpected transport command: %s", command)
	}
	script := strings.TrimSuffix(strings.TrimPrefix(command, prefix), `"`)
	for _, scenario := range []string{"new", "existing", "other-gateway", "query-error", "create-error"} {
		t.Run(scenario, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "route-test.ps1")
			if err := os.WriteFile(path, []byte(transportRouteMocks+script+"\nWrite-Output ('writes=' + $script:writes)\n"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-File", path)
			statePath := filepath.Join(filepath.Dir(path), "state.txt")
			cmd.Env = append(os.Environ(), "VPNGATEWAY=203.0.113.10", "ANYCONNECT_SPLIT_LOCAL_GATEWAY=192.0.2.1", "ANYCONNECT_SPLIT_LOCAL_INTERFACE=16", "ROUTE_TEST_SCENARIO="+scenario, "ANYCONNECT_SPLIT_STATE_FILE="+statePath)
			output, err := cmd.CombinedOutput()
			if strings.HasSuffix(scenario, "-error") {
				if err == nil {
					t.Fatalf("route failure ignored: %s", output)
				}
				return
			}
			want := "writes=1"
			if scenario == "existing" {
				want = "writes=0"
			}
			if err != nil || !strings.Contains(string(output), want) {
				t.Fatalf("route scenario %s: %v: %s", scenario, err, output)
			}
			marker, markerErr := os.ReadFile(statePath + ".transport")
			if scenario == "existing" {
				if !os.IsNotExist(markerErr) {
					t.Fatal("pre-existing route must not be marked as owned")
				}
			} else {
				var ownership transportRouteOwnership
				if markerErr != nil || json.Unmarshal(marker, &ownership) != nil || ownership.validate() != nil {
					t.Fatalf("created route missing valid ownership receipt: %s %v", marker, markerErr)
				}
			}
		})
	}
}

const transportRouteMocks = `
$script:writes=0
function Get-NetRoute {
    [CmdletBinding()]param($AddressFamily,$InterfaceIndex,$PolicyStore)
    if ($InterfaceIndex -ne 16 -or $AddressFamily -ne 'IPv4' -or $PolicyStore -ne 'ActiveStore') { throw 'incorrect route query' }
    if ($env:ROUTE_TEST_SCENARIO -eq 'query-error') { throw 'query denied' }
    if ($env:ROUTE_TEST_SCENARIO -eq 'existing') { [pscustomobject]@{DestinationPrefix='203.0.113.10/32';NextHop='192.0.2.1'} }
    if ($env:ROUTE_TEST_SCENARIO -eq 'other-gateway') { [pscustomobject]@{DestinationPrefix='203.0.113.10/32';NextHop='192.0.2.99'} }
}
function New-NetRoute {
    [CmdletBinding()]param($DestinationPrefix,$InterfaceIndex,$NextHop,$RouteMetric,$PolicyStore)
    if ($DestinationPrefix -ne '203.0.113.10/32' -or $InterfaceIndex -ne 16 -or $NextHop -ne '192.0.2.1' -or $RouteMetric -ne 1 -or $PolicyStore -ne 'ActiveStore') { throw 'incorrect route creation' }
    if ($env:ROUTE_TEST_SCENARIO -eq 'create-error') { throw 'create denied' }
    $script:writes++
}
`

func TestReadStateInterfaceNameRejectsEmpty(t *testing.T) {
	s := &Session{statePath: filepath.Join(t.TempDir(), "state.txt")}
	if err := os.WriteFile(s.statePath, []byte("\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if name, err := s.readStateInterfaceName(); err == nil {
		t.Fatalf("empty state accepted: %q", name)
	}
}
