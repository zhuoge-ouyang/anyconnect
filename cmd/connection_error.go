package main

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"strings"

	"github.com/user/anyconnect-split/internal/connectionerr"
	"github.com/user/anyconnect-split/internal/tun"
)

type connectionFailure struct {
	Code, Phase, Message, Action string
}

func describeConnectionFailure(err error) connectionFailure {
	failure := connectionFailure{Code: "connection_failed", Phase: "connection", Message: "连接未完成。", Action: "查看日志中的失败步骤后重试。"}
	var classified *connectionerr.Error
	if errors.As(err, &classified) {
		failure.Code, failure.Phase = classified.Code, classified.Phase
	}
	var cert x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var network *net.OpError
	switch {
	case errors.Is(err, tun.ErrOpenConnectAuthentication):
		failure.Code, failure.Phase = "authentication", "authentication"
	case errors.Is(err, context.DeadlineExceeded):
		failure.Code = "stage_timeout"
	case errors.As(err, &cert), errors.As(err, &hostname), errors.As(err, &invalid):
		failure.Code, failure.Phase = "tls_certificate", "authentication"
	case errors.As(err, &network):
		failure.Code = "server_unreachable"
	case err != nil && (strings.Contains(strings.ToLower(err.Error()), "sing-box exited before tun became ready") || strings.Contains(strings.ToLower(err.Error()), "cannot create a file when that file already exists")):
		failure.Code, failure.Phase = "tun_adapter", "tunnel"
	}
	switch failure.Code {
	case "tools_missing":
		failure.Message, failure.Action = "连接组件缺失或无法启动。", "请重新安装完整程序，并检查安全软件是否隔离了连接组件。"
	case "server_unreachable":
		failure.Message, failure.Action = "无法连接 VPN 服务器。", "请检查本地网络和服务器地址；网络正常时可尝试其他节点。"
	case "tls_certificate":
		failure.Message, failure.Action = "VPN 服务器证书验证失败。", "请检查系统时间，并联系服务商核实证书；不要跳过证书验证。"
	case "authentication":
		failure.Message, failure.Action = "VPN 认证失败。", "请确认账号/密码正确且有当前节点权限。若已在服务商处改过密码，点“重试连接”会打开登录框，输入新密码即可；勾选“记住”会同时更新已保存的密码。"
	case "stage_timeout":
		failure.Message, failure.Action = "当前连接步骤等待超时。", "请查看失败步骤和网络状态后重新连接。"
	case "tun_adapter":
		failure.Message, failure.Action = "分流内核启动失败：检测到 TUN 网卡未就绪或上一次连接残留。", "请重新连接一次；仍失败时请先退出分流守卫再重新打开。"
	case "route_partial":
		failure.Message, failure.Action = "部分分流路由未生效。", "请查看日志中的失败条目并重试；当前连接不能保证按预期分流。"
	case "cisco_service":
		failure.Message, failure.Action = "Cisco VPN 服务不可用。", "请检查 Cisco Secure Client 安装和服务状态后重试。"
	}
	return failure
}

func connectionFailureMessage(err error) string {
	failure := describeConnectionFailure(err)
	return failure.Message + "\n\n" + failure.Action + "\n可通过“查看日志”获取详细信息。"
}
