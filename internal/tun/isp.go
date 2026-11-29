package tun

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/user/anyconnect-split/internal/config"
)

type ISPProxyOptions struct {
	Server   string
	Port     int
	Username string
	Password string
}

func cloneISPProxy(proxy *ISPProxyOptions) *ISPProxyOptions {
	if proxy == nil {
		return nil
	}
	copy := *proxy
	return &copy
}

func validateISPProxy(proxy *ISPProxyOptions) error {
	if proxy == nil {
		return nil
	}
	if err := (config.ISPProxyConfig{
		Enabled: true, Server: proxy.Server, Port: proxy.Port,
		Protocol: "socks5", CredentialTarget: config.DefaultISPCredentialTarget,
	}).Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(proxy.Username) == "" || strings.TrimSpace(proxy.Password) == "" {
		return fmt.Errorf("ISP 代理缺少认证凭据，已停止连接")
	}
	if len(proxy.Username) > 255 || len(proxy.Password) > 255 {
		return fmt.Errorf("ISP SOCKS5 凭据超过协议长度限制")
	}
	return nil
}

// SetISPProxy changes the next generated configuration. The caller refreshes
// the active TUN only after this validates and takes its own copy of credentials.
func (s *Session) SetISPProxy(proxy *ISPProxyOptions) error {
	if err := validateISPProxy(proxy); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.ISPProxy = cloneISPProxy(proxy)
	return nil
}

func (s *Session) prepareSingBoxCommand(configPath string, data []byte) (*exec.Cmd, error) {
	if s.opts.ISPProxy != nil {
		cmd := exec.Command(s.opts.SingBoxPath, "run", "--config", "stdin", "--directory", s.opts.DataDir)
		cmd.Stdin = bytes.NewReader(data)
		return cmd, nil
	}
	if err := os.WriteFile(configPath, data, 0644); err != nil {
		return nil, err
	}
	return exec.Command(s.opts.SingBoxPath, "run", "-c", configPath), nil
}

func claudeProcessNames() []string {
	// sing-box matches process basenames exactly, including their case.
	return []string{"claude.exe", "Claude.exe"}
}

func claudeDomains() []string {
	return []string{"claude.ai", "claude.com", "claude.app", "anthropic.com", "claudeusercontent.com", "claudemcpcontent.com"}
}

// shortUsernameRunes 以下长度的用户名只按完整字段脱敏：整串替换一个很短的
// 用户名（比如 "ab"）会把正常日志里碰巧出现的字母也换掉，日志就没法看了（E6）。
const shortUsernameRunes = 4

func redactISPLog(line string, proxy *ISPProxyOptions) string {
	if proxy == nil {
		return line
	}
	// 密码不管多短都整串替换：宁可误伤日志，也不能泄露。
	if proxy.Password != "" {
		line = strings.ReplaceAll(line, proxy.Password, "[redacted]")
	}
	if user := proxy.Username; user != "" {
		if len([]rune(user)) >= shortUsernameRunes {
			line = strings.ReplaceAll(line, user, "[redacted]")
		} else {
			line = redactWholeField(line, user)
		}
	}
	return line
}

// redactWholeField 只替换前后都不是字母、数字、'.'、'_'、'-'、'@' 的 value，
// 也就是作为独立字段出现的用户名（"user=ab"、"for ab:" 之类）。
func redactWholeField(line, value string) string {
	isWordByte := func(b byte) bool {
		return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' ||
			b == '.' || b == '_' || b == '-' || b == '@' || b >= 0x80
	}
	var out strings.Builder
	i := 0
	for {
		j := strings.Index(line[i:], value)
		if j < 0 {
			out.WriteString(line[i:])
			return out.String()
		}
		start, end := i+j, i+j+len(value)
		before := start == 0 || !isWordByte(line[start-1])
		after := end == len(line) || !isWordByte(line[end])
		out.WriteString(line[i:start])
		if before && after {
			out.WriteString("[redacted]")
		} else {
			out.WriteString(value)
		}
		i = end
	}
}

func logSingBoxPipe(pipe io.Reader, proxy *ISPProxyOptions, keepNoise bool) {
	copySingBoxLog(pipe, proxy, keepNoise, log.Printf, time.Now)
}
