package main

import (
	"context"
	"errors"
	"testing"

	"github.com/user/anyconnect-split/internal/monitor"
)

func TestDecideNetworkChangeIgnoresUnchangedUplink(t *testing.T) {
	current := uplink{Gateway: "192.168.3.1", InterfaceIndex: 12}
	route := monitor.DefaultRoute{Gateway: "192.168.3.1", InterfaceIndex: 12}
	if got := decideNetworkChange("route", true, current, route, nil); got != networkChangeIgnore {
		t.Fatalf("decideNetworkChange() = %v, want ignore for an unchanged gateway", got)
	}
}

func TestDecideNetworkChangeReconnectsWhenInterfaceChanges(t *testing.T) {
	current := uplink{Gateway: "192.168.3.1", InterfaceIndex: 12}
	route := monitor.DefaultRoute{Gateway: "192.168.3.1", InterfaceIndex: 21}
	if got := decideNetworkChange("route", true, current, route, nil); got != networkChangeReconnect {
		t.Fatalf("decideNetworkChange() = %v, want reconnect when the interface changes", got)
	}
}

func TestDecideNetworkChangeReconnectsWhenGatewayChanges(t *testing.T) {
	current := uplink{Gateway: "192.168.3.1", InterfaceIndex: 12}
	route := monitor.DefaultRoute{Gateway: "10.21.0.1", InterfaceIndex: 12}
	if got := decideNetworkChange("route", true, current, route, nil); got != networkChangeReconnect {
		t.Fatalf("decideNetworkChange() = %v, want reconnect when the gateway changes", got)
	}
}

func TestDecideNetworkChangeIgnoresWhenNotConnected(t *testing.T) {
	current := uplink{Gateway: "192.168.3.1", InterfaceIndex: 12}
	route := monitor.DefaultRoute{Gateway: "10.21.0.1", InterfaceIndex: 21}
	if got := decideNetworkChange("route", false, current, route, nil); got != networkChangeIgnore {
		t.Fatalf("decideNetworkChange() = %v, want ignore while disconnected", got)
	}
	if got := decideNetworkChange("resume", false, current, route, nil); got != networkChangeIgnore {
		t.Fatalf("decideNetworkChange(resume) = %v, want ignore while disconnected", got)
	}
}

func TestDecideNetworkChangeSkipsReconnectWhenUplinkIsUnknown(t *testing.T) {
	current := uplink{Gateway: "192.168.3.1", InterfaceIndex: 12}
	if got := decideNetworkChange("route", true, current, monitor.DefaultRoute{}, errors.New("no route")); got != networkChangeIgnore {
		t.Fatalf("decideNetworkChange() = %v, want ignore while the uplink route cannot be read", got)
	}
}

// 唤醒后上行链路没变：先确认隧道，不要无条件整链重连；
// 链路变了或读不到时，休眠期间的隧道不可信，直接重连。
func TestDecideNetworkChangeAfterResume(t *testing.T) {
	current := uplink{Gateway: "192.168.3.1", InterfaceIndex: 12}
	same := monitor.DefaultRoute{Gateway: "192.168.3.1", InterfaceIndex: 12}
	if got := decideNetworkChange("resume", true, current, same, nil); got != networkChangeVerify {
		t.Fatalf("decideNetworkChange(resume, unchanged) = %v, want verify before reconnecting", got)
	}
	moved := monitor.DefaultRoute{Gateway: "10.21.0.1", InterfaceIndex: 21}
	if got := decideNetworkChange("resume", true, current, moved, nil); got != networkChangeReconnect {
		t.Fatalf("decideNetworkChange(resume, moved) = %v, want reconnect when the uplink changed", got)
	}
	if got := decideNetworkChange("resume", true, current, monitor.DefaultRoute{}, errors.New("no route")); got != networkChangeReconnect {
		t.Fatalf("decideNetworkChange(resume) = %v, want reconnect without a readable uplink", got)
	}
}

type scriptedProber struct {
	results []error
	calls   int
}

func (p *scriptedProber) ProbeTunnel(context.Context) error {
	p.calls++
	if p.calls <= len(p.results) {
		return p.results[p.calls-1]
	}
	return errors.New("no more scripted results")
}

func TestProbeTunnelWithRetries(t *testing.T) {
	down := errors.New("probe failed")
	ok := &scriptedProber{results: []error{down, nil}}
	if passed := probeTunnelWithRetries(ok, 0, 3, 0); !passed || ok.calls != 2 {
		t.Fatalf("recovered tunnel: passed=%v calls=%d, want true after 2 probes", passed, ok.calls)
	}
	dead := &scriptedProber{results: []error{down, down, down}}
	if probeTunnelWithRetries(dead, 0, 3, 0) || dead.calls != 3 {
		t.Fatalf("dead tunnel: calls=%d, want false after 3 probes", dead.calls)
	}
}

func TestDecideNetworkChangeIgnoresRouteWithoutInterface(t *testing.T) {
	current := uplink{Gateway: "192.168.3.1", InterfaceIndex: 12}
	route := monitor.DefaultRoute{Gateway: "10.21.0.1"}
	if got := decideNetworkChange("route", true, current, route, nil); got != networkChangeIgnore {
		t.Fatalf("decideNetworkChange() = %v, want ignore when the route has no interface index", got)
	}
}

func TestDecideNetworkChangeIgnoresWithoutRecordedGateway(t *testing.T) {
	route := monitor.DefaultRoute{Gateway: "192.168.3.1", InterfaceIndex: 12}
	if got := decideNetworkChange("route", true, uplink{}, route, nil); got != networkChangeIgnore {
		t.Fatalf("decideNetworkChange() = %v, want ignore when the session never recorded a gateway", got)
	}
	if got := decideNetworkChange("resume", true, uplink{}, route, nil); got != networkChangeReconnect {
		t.Fatalf("decideNetworkChange(resume) = %v, want reconnect after resume", got)
	}
}
