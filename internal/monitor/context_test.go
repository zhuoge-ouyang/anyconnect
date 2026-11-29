package monitor

import (
	"context"
	"errors"
	"testing"
)

func TestCancelledRouteQueriesDoNotResolveSystemCommands(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name  string
		query func(context.Context) (DefaultRoute, error)
	}{
		{"IPv4", GetDefaultRouteContext},
		{"IPv6", GetDefaultIPv6RouteContext},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route, err := tc.query(ctx)
			if !errors.Is(err, context.Canceled) || route != (DefaultRoute{}) {
				t.Fatalf("cancelled query = %+v, %v; want empty route and context.Canceled", route, err)
			}
		})
	}
}
