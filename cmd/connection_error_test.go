package main

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/user/anyconnect-split/internal/connectionerr"
	"github.com/user/anyconnect-split/internal/tun"
)

func TestDescribeConnectionFailureUsesStableCodes(t *testing.T) {
	for _, test := range []struct {
		code, text string
	}{
		{"tools_missing", "组件"}, {"server_unreachable", "服务器"},
		{"tls_certificate", "证书"}, {"authentication", "认证"},
		{"stage_timeout", "超时"}, {"tun_adapter", "TUN"},
		{"route_partial", "部分"}, {"cisco_service", "Cisco"},
	} {
		t.Run(test.code, func(t *testing.T) {
			cause := errors.New("backend detail")
			err := connectionerr.Wrap(test.code, "test-stage", cause)
			got := describeConnectionFailure(fmt.Errorf("connect: %w", err))
			if got.Code != test.code || got.Phase != "test-stage" || !strings.Contains(got.Message, test.text) || got.Action == "" || !errors.Is(err, cause) {
				t.Fatalf("classification = %+v, unwrap=%v", got, errors.Is(err, cause))
			}
		})
	}
}

func TestDescribeConnectionFailureRecognizesUnderlyingCauses(t *testing.T) {
	for _, test := range []struct {
		err  error
		code string
	}{
		{fmt.Errorf("wrapped: %w", tun.ErrOpenConnectAuthentication), "authentication"},
		{context.DeadlineExceeded, "stage_timeout"},
		{x509.UnknownAuthorityError{}, "tls_certificate"},
		{&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("refused")}, "server_unreachable"},
		{errors.New("unknown"), "connection_failed"},
	} {
		if got := describeConnectionFailure(test.err); got.Code != test.code {
			t.Fatalf("%T: code = %q, want %q", test.err, got.Code, test.code)
		}
	}
}
