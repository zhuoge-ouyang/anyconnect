// Package diagnostics builds a bounded, redacted support preview. It never
// reads configuration or credential stores and never sends reports anywhere.
package diagnostics

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Report struct {
	GeneratedAt                                                time.Time
	Status, Site, Backend, Version, CLIPath, Health, LastError string
	Routes                                                     int
}

var (
	sensitiveLine = regexp.MustCompile(`(?i)(?:--(?:user(?:name)?|password|passwd|token|authcookie|cookie|secret)["']?(?:[=:\s]|$)|(?:^|\s)/(?:user|password|token)["']?(?:[=:\s]|$)|(?:^|\s)-(?:u|p)(?:[=\s]|$)|(?:^|[^A-Za-z0-9_./@%+\-])["']?(?:user(?:name)?|saved_username|password|passwd|pwd|(?:access[_-]?|refresh[_-]?)?token|api[_-]?key|client[_-]?secret|secret|credentials?|email|(?:proxy-)?authorization|(?:set-)?cookie|密码|用户名|令牌|验证码|邮箱)["']?\s*[:=：])`)
	urls          = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]+:(?://|\\/\\/)[^\s<>"']+`)
	emails        = regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}`)
	userPaths     = regexp.MustCompile(`(?i)((?:[a-z]:[\\/]+Users|[\\/]home|[\\/]Users)[\\/]+)[^\\/\r\n]+`)
	ipv4          = regexp.MustCompile(`(?:[0-9]{1,3}\.){3}[0-9]{1,3}`)
	ipv6          = regexp.MustCompile(`[0-9A-Fa-f:.]+(?:%[A-Za-z0-9_.-]+)?`)
	reportVersion = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+){2,3}$`)
)

// Redact deliberately drops whole sensitive lines, including quoted values
// containing spaces. Free text without recognizable markers still needs review.
func Redact(text string) string {
	lines := strings.Split(text, "\n")
	var quote byte
	hideIndented, pendingValue := false, false
	depth := 0
	for i, line := range lines {
		if quote != 0 || depth > 0 || pendingValue || (hideIndented && strings.HasPrefix(line, " ")) || (hideIndented && strings.HasPrefix(line, "\t")) {
			if quote != 0 {
				quote = unfinishedQuote(line, quote)
			} else {
				quote = unfinishedQuote(line, 0)
				depth += containerDepth(line)
				if depth < 0 {
					depth = 0
				}
			}
			pendingValue = pendingValue && strings.TrimSpace(line) == ""
			lines[i] = "[已隐藏敏感字段续行]"
			continue
		}
		markerText := strings.ReplaceAll(line, `\"`, `"`)
		if match := sensitiveLine.FindStringIndex(markerText); match != nil {
			value := strings.TrimSpace(markerText[match[1]:])
			hideIndented, pendingValue = true, value == ""
			quote = unfinishedQuote(line, 0)
			if strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[") {
				depth = containerDepth(value)
			}
			lines[i] = "[已隐藏敏感字段所在行]"
			continue
		}
		if strings.TrimSpace(line) != "" {
			hideIndented = false
		}
		line = urls.ReplaceAllStringFunc(line, redactURL)
		lines[i] = redactIdentifiers(line)
	}
	return strings.Join(lines, "\n")
}

func unfinishedQuote(text string, quote byte) byte {
	for i := 0; i < len(text); i++ {
		char := text[i]
		if quote != 0 {
			if char == '\\' && quote == '"' {
				i++
			} else if char == quote {
				quote = 0
			}
		} else if char == '\'' || char == '"' {
			quote = char
		}
	}
	return quote
}

func containerDepth(text string) int {
	depth := 0
	var quote byte
	for i := 0; i < len(text); i++ {
		char := text[i]
		if quote != 0 {
			if char == '\\' && quote == '"' {
				i++
			} else if char == quote {
				quote = 0
			}
			continue
		}
		switch char {
		case '\'', '"':
			quote = char
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		}
	}
	return depth
}

func redactURL(raw string) string {
	u, err := url.Parse(strings.ReplaceAll(raw, `\/`, `/`))
	if err != nil {
		return "[URL 已隐藏]"
	}
	u.User, u.RawQuery, u.Fragment, u.RawFragment = nil, "", "", ""
	u.ForceQuery = false
	if _, err := netip.ParseAddr(u.Hostname()); err == nil {
		host := "redacted-ip.invalid"
		if port := u.Port(); port != "" {
			host += ":" + port
		}
		u.Host = host
	}
	u.Path = redactIdentifiers(u.Path)
	u.RawPath = ""
	return u.String()
}

func redactIdentifiers(text string) string {
	text = emails.ReplaceAllString(text, "REDACTED_EMAIL")
	text = userPaths.ReplaceAllString(text, "${1}REDACTED_USER")
	text = ipv6.ReplaceAllStringFunc(text, func(candidate string) string {
		if strings.Contains(candidate, ":") {
			if _, err := netip.ParseAddr(candidate); err == nil {
				return "REDACTED_IP"
			}
		}
		return candidate
	})
	return ipv4.ReplaceAllStringFunc(text, func(candidate string) string {
		if _, err := netip.ParseAddr(candidate); err == nil {
			return "REDACTED_IP"
		}
		return candidate
	})
}

func Build(r Report, logText string) string {
	version := "[版本信息格式异常]"
	if reportVersion.MatchString(r.Version) {
		version = r.Version
	}
	header := fmt.Sprintf("分流守卫诊断预览\n生成时间：%s\n版本：%s\n", r.GeneratedAt.Format(time.RFC3339), version)
	body := fmt.Sprintf("状态：%s\n线路：%s\n后端：%s\nCisco CLI：%s\n路由数量：%d\n最近错误：%s\n\n网络检查（仅本次采样）：\n%s\n\n最近日志（最多 64 KiB；已按常见敏感字段脱敏）：\n%s\n", r.Status, r.Site, r.Backend, r.CLIPath, r.Routes, r.LastError, r.Health, logText)
	return header + Redact(body) + "\n自动脱敏无法识别所有自由文本，请检查预览后自行选择保存。未上传任何数据。\n"
}
