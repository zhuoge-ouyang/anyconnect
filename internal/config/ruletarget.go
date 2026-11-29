package config

import (
	"errors"
	"net"
	"strings"
)

// RuleKind 区分分流规则的目标类型：域名后缀，或者 IP/CIDR。
type RuleKind int

const (
	RuleDomain RuleKind = iota + 1
	RuleCIDR
)

var (
	errRuleTargetEmpty  = errors.New("请输入有效的网址、域名或 IP/CIDR")
	errRuleTargetDomain = errors.New("域名格式无效；请检查网址或 IP 地址")
	errRuleTargetPrefix = errors.New("CIDR 前缀长度无效")
)

// ParseRuleTarget 把用户输入（网址、域名、IP 或 CIDR）解析成规范化的规则目标。
//
// 管理台在提交前已经做过同样的识别；Go 侧在写配置前统一再校验一次，
// 因为命令管道接受任何本机管理员进程的输入，不能只信任界面。
// 规则与管理台的 Target.Parse 保持一致：IP 字面量一律按 IP/CIDR 处理，
// 不会被当成域名后缀写进域名名单。
func ParseRuleTarget(raw string) (RuleKind, string, error) {
	value := strings.TrimSpace(raw)
	if value == "" || strings.ContainsAny(value, " \t\r\n") {
		return 0, "", errRuleTargetEmpty
	}
	if canon, ok := canonicalCIDR(value); ok {
		return RuleCIDR, canon, nil
	}
	// “IP/数字”却不是合法 CIDR（例如 /33）时直接报错，不能把斜杠后面当成
	// 网址路径截掉，再悄悄收成 /32。
	if !strings.Contains(value, "://") {
		if i := strings.Index(value, "/"); i > 0 && net.ParseIP(value[:i]) != nil {
			return 0, "", errRuleTargetPrefix
		}
	}
	host := hostFromRuleInput(value)
	if host == "" {
		return 0, "", errRuleTargetEmpty
	}
	if ip := net.ParseIP(host); ip != nil {
		canon, _ := canonicalCIDR(ip.String())
		return RuleCIDR, canon, nil
	}
	if !validDomain(host) {
		return 0, "", errRuleTargetDomain
	}
	return RuleDomain, host, nil
}

// hostFromRuleInput 去掉协议、用户信息、路径、端口和 IPv6 方括号，只留下主机名。
func hostFromRuleInput(raw string) string {
	host := strings.TrimSpace(raw)
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if i := strings.LastIndex(host, "@"); i >= 0 {
		host = host[i+1:]
	}
	if strings.HasPrefix(host, "[") {
		if end := strings.Index(host, "]"); end > 0 {
			return host[1:end]
		}
		return ""
	}
	// 只有一个冒号时才是端口；多个冒号是没有方括号的 IPv6 字面量。
	if strings.Count(host, ":") == 1 {
		host = host[:strings.Index(host, ":")]
	}
	return strings.ToLower(strings.Trim(host, "."))
}

// validDomain 只接受 ASCII 域名（国际化域名由管理台先转换成 punycode）：
// 至少两级，每级 1–63 个字母、数字或连字符，不以连字符开头或结尾，
// 顶级域以字母开头（排除 1.2.3.4 这类 IP），总长不超过 253。
func validDomain(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	tld := labels[len(labels)-1]
	return tld[0] >= 'a' && tld[0] <= 'z'
}
