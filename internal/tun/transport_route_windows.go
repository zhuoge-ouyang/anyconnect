package tun

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"

	"github.com/user/anyconnect-split/internal/route"
)

type transportRouteOwnership struct {
	DestinationPrefix string `json:"destination_prefix"`
	InterfaceIndex    int    `json:"interface_index"`
	NextHop           string `json:"next_hop"`
}

// ownedTransportRouteMetric 是连接脚本创建保护路由时使用的路由跃点。
const ownedTransportRouteMetric = 1

func (route transportRouteOwnership) validate() error {
	prefix, err := netip.ParsePrefix(route.DestinationPrefix)
	if err != nil || !prefix.Addr().Is4() || prefix.Bits() != 32 || route.InterfaceIndex <= 0 {
		return fmt.Errorf("invalid owned VPN transport route")
	}
	gateway, err := netip.ParseAddr(route.NextHop)
	if err != nil || !gateway.Is4() || gateway.IsUnspecified() {
		return fmt.Errorf("invalid owned VPN transport gateway")
	}
	return nil
}

// 测试里可以替换；生产环境直接调用 IP Helper API（GetIpForwardEntry2 /
// DeleteIpForwardEntry2）。以前这里每次断开都起一个 PowerShell 跑
// Get-NetRoute | Remove-NetRoute，约 1.5 秒。
var (
	lookupTransportRoute = route.LookupRouteEntry
	deleteTransportRoute = route.DeleteRouteEntry
)

// Never delete a server /32 solely because it appears in ProtectedCIDRs: an
// identical pre-existing route belongs to the user. Only the script's explicit
// creation receipt authorizes removal, with the complete route tuple and the
// metric the script used.
func (s *Session) cleanupOwnedTransportRoute() error {
	if s.statePath == "" {
		return nil
	}
	marker := s.statePath + ".transport"
	data, err := os.ReadFile(marker)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var owned transportRouteOwnership
	if err := json.Unmarshal(data, &owned); err != nil {
		return fmt.Errorf("read owned VPN transport route: %w", err)
	}
	if err := owned.validate(); err != nil {
		return err
	}
	exists, metric, err := lookupTransportRoute(owned.DestinationPrefix, owned.NextHop, owned.InterfaceIndex)
	if err != nil {
		return fmt.Errorf("look up owned VPN transport route: %w", err)
	}
	if exists && metric == ownedTransportRouteMetric {
		if err := deleteTransportRoute(owned.DestinationPrefix, owned.NextHop, owned.InterfaceIndex); err != nil {
			return fmt.Errorf("remove owned VPN transport route: %w", err)
		}
	}
	return os.Remove(marker)
}
