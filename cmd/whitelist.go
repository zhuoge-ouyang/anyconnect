package main

import (
	"fmt"
	"sync"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/dashboard"
)

type whitelistResult struct {
	Status  string
	Message string
}

type whitelistRuntime struct {
	mu       sync.Mutex
	result   whitelistResult
	revision uint64
}

func (r *whitelistRuntime) set(status, message string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.result = whitelistResult{status, message}
	r.revision++
}

func (r *whitelistRuntime) snapshot() (whitelistResult, uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.result, r.revision
}

func (r *whitelistRuntime) appliedIfPending() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.result.Status == "saved" {
		r.result = whitelistResult{"applied", "已保存的白名单已随本次连接或模式切换加载；网站实际访问仍需验证。"}
		r.revision++
	}
}

// Persist a complete candidate before exposing it to the session or dashboard.
// Copy the slices as well: append/remove must not mutate the active backing array.
func persistWhitelistChange(cfg *config.Config, action dashboard.Action, value string, save func(*config.Config) error) (bool, error) {
	candidate := *cfg
	candidate.ForeignDomains = append([]string(nil), cfg.ForeignDomains...)
	candidate.ForeignCIDRs = append([]string(nil), cfg.ForeignCIDRs...)
	candidate.DomesticDomains = append([]string(nil), cfg.DomesticDomains...)
	candidate.RemovedDefaultDomesticDomains = append([]string(nil), cfg.RemovedDefaultDomesticDomains...)
	candidate.DomesticCIDRs = append([]string(nil), cfg.DomesticCIDRs...)
	changed := false
	switch action {
	case dashboard.ActionAddForeignSite:
		group, ok := config.FindWebsiteGroup(value)
		if !ok {
			return false, fmt.Errorf("该网站暂无已确认的关联域名，请选择仅添加当前域名")
		}
		for _, item := range group.Domains {
			changed = candidate.AddForeignDomain(item.Domain) || changed
		}
	case dashboard.ActionAddForeignDomain:
		changed = candidate.AddForeignDomain(value)
	case dashboard.ActionAddForeignCIDR:
		changed = candidate.AddForeignCIDR(value)
	case dashboard.ActionRemoveForeignDomain:
		changed = candidate.RemoveForeignDomain(value)
	case dashboard.ActionRemoveForeignCIDR:
		changed = candidate.RemoveForeignCIDR(value)
	case dashboard.ActionAddDomesticDomain:
		changed = candidate.AddDomesticDomain(value)
	case dashboard.ActionAddDomesticCIDR:
		changed = candidate.AddDomesticCIDR(value)
	case dashboard.ActionRemoveDomesticDomain:
		changed = candidate.RemoveDomesticDomain(value)
	case dashboard.ActionRemoveDomesticCIDR:
		changed = candidate.RemoveDomesticCIDR(value)
	default:
		return false, fmt.Errorf("unsupported whitelist action %q", action)
	}
	if !changed {
		return false, nil
	}
	if err := save(&candidate); err != nil {
		return false, fmt.Errorf("保存白名单失败，运行规则未更新：%w", err)
	}
	cfg.ForeignDomains = candidate.ForeignDomains
	cfg.ForeignCIDRs = candidate.ForeignCIDRs
	cfg.DomesticDomains = candidate.DomesticDomains
	cfg.RemovedDefaultDomesticDomains = candidate.RemovedDefaultDomesticDomains
	cfg.DomesticCIDRs = candidate.DomesticCIDRs
	return true, nil
}

func isDomesticWhitelistAction(action dashboard.Action) bool {
	switch action {
	case dashboard.ActionAddDomesticDomain, dashboard.ActionAddDomesticCIDR, dashboard.ActionRemoveDomesticDomain, dashboard.ActionRemoveDomesticCIDR:
		return true
	}
	return false
}

func whitelistRefreshResult(connected, activeMode, tunBackend, tunActive bool, refresh func() error) whitelistResult {
	if !connected {
		return whitelistResult{"saved", "白名单已保存；连接后应用。"}
	}
	if !activeMode {
		return whitelistResult{"saved", "白名单已保存；当前模式不使用这组名单，切换对应模式后应用。"}
	}
	if tunBackend && !tunActive {
		return whitelistResult{"saved", "白名单已保存；TUN 未就绪，请重新连接后应用。"}
	}
	if err := refresh(); err != nil {
		return whitelistResult{"error", "白名单已保存，但运行规则刷新失败：" + err.Error()}
	}
	if !tunBackend {
		return whitelistResult{"unverified", "白名单已保存，已执行静态路由刷新；该后端的子域与资源覆盖仍需实测。"}
	}
	return whitelistResult{"applied", "白名单已保存，TUN 规则已重新加载；网站实际访问仍需验证。"}
}
