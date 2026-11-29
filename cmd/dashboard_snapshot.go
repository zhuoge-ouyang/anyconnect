package main

import (
	"strconv"
	"time"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/dashboard"
	"github.com/user/anyconnect-split/internal/tray"
)

// dashboardSnapshotInputs 是构建管理台快照需要的全部输入。
//
// T3-1 的第一步：先把 main() 里“拼快照”这段纯逻辑搬出来，行为与时序都不变，
// 但变成了可以直接单测的函数。等连接控制器真正落地时，这里就是控制器向外
// 发布状态的唯一出口。
type dashboardSnapshotInputs struct {
	Status tray.Status
	Config *config.Config

	RouteCount    int
	Backend       string
	NetworkHealth string

	ConnectionBusy     bool
	CanDisconnect      bool
	MaintenanceBusy    bool
	MaintenanceMessage string

	WhitelistStatus   string
	WhitelistMessage  string
	WhitelistRevision uint64

	SiteDetails []dashboard.SiteDetail
	ConnectedAt time.Time
	// OpenRules 是托盘“添加分流规则…”最近一次请求；nil 表示没有请求过。
	OpenRules *rulesWindowRequest
}

// rulesWindowRequest 是一次“打开分流规则窗口”的请求。ID 每次都不同，
// 管理台据此判断是不是新请求；At 让刚启动的管理台忽略很久以前的请求。
type rulesWindowRequest struct {
	ID string
	At time.Time
}

func newRulesWindowRequest(now time.Time) *rulesWindowRequest {
	return &rulesWindowRequest{ID: strconv.FormatInt(now.UnixNano(), 10), At: now}
}

// buildDashboardSnapshot 把运行时状态映射成写盘用的快照。除了组装，不做
// 任何判断（“能不能断开”“路由数怎么算”由调用方决定）。
func buildDashboardSnapshot(in dashboardSnapshotInputs) dashboard.Snapshot {
	backend := in.Backend
	if backend == "" {
		backend = "未连接"
	}
	status := in.Status
	snapshot := dashboard.Snapshot{
		State:              status.State,
		Phase:              status.Phase,
		ErrorCode:          status.ErrorCode,
		ErrorAction:        status.ErrorAction,
		ConnectionBusy:     in.ConnectionBusy,
		CanDisconnect:      in.CanDisconnect,
		StatusText:         status.StatusText,
		CurrentSite:        status.CurrentSite,
		SplitTunnelEnabled: status.SplitEnabled,
		SplitMode:          status.SplitMode,
		AutoStartEnabled:   status.AutoStart,
		Backend:            backend,
		RouteCount:         in.RouteCount,
		LastError:          status.LastError,
		NetworkHealth:      in.NetworkHealth,
		MaintenanceBusy:    in.MaintenanceBusy,
		MaintenanceMessage: in.MaintenanceMessage,
		WhitelistStatus:    in.WhitelistStatus,
		WhitelistMessage:   in.WhitelistMessage,
		WhitelistRevision:  in.WhitelistRevision,
		SiteDetails:        in.SiteDetails,
		WebsiteGroups:      config.WebsiteGroups(),
		ConnectedAt:        in.ConnectedAt,
		UpdatedAt:          time.Now(),
	}
	if in.Config != nil {
		snapshot.OriginalGateway = in.Config.OriginalGateway
		snapshot.OriginalInterface = in.Config.OriginalInterfaceIndex
		snapshot.OriginalIPv6Gateway = in.Config.OriginalIPv6Gateway
		snapshot.OriginalIPv6IfIndex = in.Config.OriginalIPv6Interface
		snapshot.IPv6SplitEnabled = in.Config.IPv6SplitEnabled
		snapshot.ForeignDomains = in.Config.ForeignDomains
		snapshot.ForeignCIDRs = in.Config.ForeignCIDRs
		snapshot.DomesticDomains = in.Config.DomesticDomains
		snapshot.DomesticCIDRs = in.Config.DomesticCIDRs
		for _, site := range in.Config.VPNSites {
			snapshot.Sites = append(snapshot.Sites, site.Name)
		}
	}
	if in.OpenRules != nil {
		snapshot.OpenRulesRequest = in.OpenRules.ID
		snapshot.OpenRulesRequestAt = in.OpenRules.At
	}
	return snapshot
}
