package main

import (
	"context"
	"time"

	"github.com/user/anyconnect-split/internal/monitor"
)

const (
	// resumeSettleDelay 让网卡在唤醒后先恢复，再做第一次隧道探测。
	resumeSettleDelay = 3 * time.Second
	// resumeProbeAttempts / resumeProbeInterval：最多探测 3 次，间隔 2 秒。
	resumeProbeAttempts = 3
	resumeProbeInterval = 2 * time.Second
)

// tunnelProber 是唤醒后确认隧道用到的最小接口（tun.Session 实现它）。
type tunnelProber interface {
	ProbeTunnel(ctx context.Context) error
}

// tunnelPassesTrafficAfterResume 在唤醒后确认隧道是否还能通流量：等网卡恢复，
// 然后最多探测 3 次，任何一次成功就算通。总耗时不超过约 12 秒，比整链重连快。
func tunnelPassesTrafficAfterResume(prober tunnelProber) bool {
	return probeTunnelWithRetries(prober, resumeSettleDelay, resumeProbeAttempts, resumeProbeInterval)
}

func probeTunnelWithRetries(prober tunnelProber, settle time.Duration, attempts int, interval time.Duration) bool {
	time.Sleep(settle)
	for attempt := 1; attempt <= attempts; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := prober.ProbeTunnel(ctx)
		cancel()
		if err == nil {
			return true
		}
		if attempt < attempts {
			time.Sleep(interval)
		}
	}
	return false
}

// networkChangeAction 是本地网络变化之后要做的事。
type networkChangeAction int

const (
	// networkChangeIgnore 表示这次变化不影响当前会话。
	networkChangeIgnore networkChangeAction = iota
	// networkChangeReconnect 表示需要断开并重连一次。
	networkChangeReconnect
	// networkChangeVerify 表示先确认隧道是否还通：通就保留会话，不通再重连。
	networkChangeVerify
)

// uplink 是当前会话认为的本地上行链路。
type uplink struct {
	Gateway        string
	InterfaceIndex int
}

// decideNetworkChange 只做判断，不执行副作用，方便测试。
//
// 规则：
//   - VPN 没连上时什么都不做，用户下次手动连接会重新读取网关。
//   - 唤醒（resume）后上行链路没变：先确认隧道（networkChangeVerify）。短暂睡眠
//     醒来时隧道往往还活着，无条件整链重连要白白断网 15–20 秒；调用方探测不通
//     （或者后端没有探测手段）时再重连。
//   - 唤醒后上行链路变了、读不到，或者会话没有记录过网关：直接重连，休眠期间的
//     隧道状态不可信。
//   - 其余变化只有在物理上行链路真的变了（网关或接口变了）时才重连。
//   - 读不到物理默认路由时不重连，交给 monitor 的断线恢复处理，避免误判。
func decideNetworkChange(reason string, connected bool, current uplink, route monitor.DefaultRoute, routeErr error) networkChangeAction {
	if !connected {
		return networkChangeIgnore
	}
	unchanged := routeErr == nil && current.Gateway != "" &&
		route.Gateway == current.Gateway && route.InterfaceIndex == current.InterfaceIndex
	if reason == "resume" {
		if unchanged {
			return networkChangeVerify
		}
		return networkChangeReconnect
	}
	if routeErr != nil {
		return networkChangeIgnore
	}
	if current.Gateway == "" {
		// 会话没有记录过本地网关（例如启动时就没检测到），没有可比对的基线，
		// 贸然重连只会来回抖。
		return networkChangeIgnore
	}
	if unchanged {
		return networkChangeIgnore
	}
	if route.InterfaceIndex <= 0 {
		return networkChangeIgnore
	}
	return networkChangeReconnect
}
