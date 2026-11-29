package main

import (
	"strings"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/dashboard"
)

// Preserve provider labels and connection parameters. Equal entries are a UI
// annotation, not evidence that the provider assigns the same egress or rights.
//
// latency 是“最近一次节点测速”的结果，按节点名索引；没有测量过的节点不带延迟，
// 界面显示“未测速”，不能用一个猜测值填上。测速失败的节点标为不可达。
func siteDetails(sites []config.VPNSite, latency map[string]siteLatency) []dashboard.SiteDetail {
	details := make([]dashboard.SiteDetail, 0, len(sites))
	for _, site := range sites {
		detail := dashboard.SiteDetail{Name: site.Name}
		for _, other := range sites {
			if site.Name != other.Name && site.ISPProxy == other.ISPProxy && strings.EqualFold(strings.TrimSpace(site.Server), strings.TrimSpace(other.Server)) && strings.TrimSpace(site.Server) != "" {
				detail.SameEntryNames = append(detail.SameEntryNames, other.Name)
			}
		}
		if measured, ok := latency[site.Name]; ok {
			switch {
			case measured.Unreachable:
				detail.LatencyUnreachable = true
				detail.LatencyMeasuredAt = measured.MeasuredAt
			case measured.MS > 0:
				detail.LatencyMS = measured.MS
				detail.LatencyMeasuredAt = measured.MeasuredAt
			}
		}
		details = append(details, detail)
	}
	return details
}
