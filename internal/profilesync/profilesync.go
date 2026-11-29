// Package profilesync reads explicitly selected local Cisco profiles and plans
// node changes. It never discovers sources, accesses credentials, or saves config.
package profilesync

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/user/anyconnect-split/internal/config"
)

const MaxProfileBytes = 1024 * 1024

type Entry struct {
	Name   string `json:"name"`
	Server string `json:"server"`
}

type Profile struct {
	Source  string  `json:"source"`
	Entries []Entry `json:"entries"`
}

type Change struct {
	Name    string   `json:"name"`
	Before  string   `json:"before"`
	After   string   `json:"after"`
	Sources []string `json:"sources"`
}

type Preview struct {
	Sources   []string         `json:"sources"`
	Added     []Change         `json:"added"`
	Updated   []Change         `json:"updated"`
	Unlisted  []config.VPNSite `json:"unlisted"`
	Protected []Change         `json:"protected"`
}

type SourceEntry struct {
	Source string `json:"source"`
	Server string `json:"server"`
}

type Conflict struct {
	Name    string        `json:"name"`
	Entries []SourceEntry `json:"entries"`
}

// ConflictError reports every name with competing addresses, without choosing a
// source. Different names pointing to the same VPN endpoint are not a conflict;
// Plan simply does not add a second name for an endpoint that already exists.
type ConflictError struct {
	Conflicts []Conflict
}

func (e *ConflictError) Error() string {
	var messages []string
	for _, conflict := range e.Conflicts {
		var entries []string
		for _, entry := range conflict.Entries {
			entries = append(entries, fmt.Sprintf("%s: %s", entry.Source, entry.Server))
		}
		messages = append(messages, fmt.Sprintf("%q (%s)", conflict.Name, strings.Join(entries, "; ")))
	}
	return "Cisco profile 同名节点地址冲突，未生成同步预览: " + strings.Join(messages, "; ")
}

// Read reads one explicitly selected local regular file. A missing, inaccessible,
// invalid, or oversized source is an error; another source is never substituted.
func Read(path string) (Profile, error) {
	if strings.TrimSpace(path) == "" || strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") {
		return Profile{}, fmt.Errorf("Cisco profile 必须是明确选择的本机文件")
	}
	source, err := filepath.Abs(path)
	if err != nil {
		return Profile{}, fmt.Errorf("解析 Cisco profile 路径: %w", err)
	}
	info, err := os.Lstat(source)
	if err != nil {
		return Profile{}, fmt.Errorf("检查 Cisco profile %q: %w", source, err)
	}
	if !info.Mode().IsRegular() {
		return Profile{}, fmt.Errorf("Cisco profile %q 不是普通本机文件", source)
	}
	if info.Size() > MaxProfileBytes {
		return Profile{}, fmt.Errorf("Cisco profile %q 超过 %d 字节限制", source, MaxProfileBytes)
	}
	file, err := os.Open(source)
	if err != nil {
		return Profile{}, fmt.Errorf("打开 Cisco profile %q: %w", source, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxProfileBytes+1))
	if err != nil {
		return Profile{}, fmt.Errorf("读取 Cisco profile %q: %w", source, err)
	}
	return Parse(source, data)
}

type xmlProfile struct {
	ServerLists []struct {
		Entries []struct {
			Names      []string `xml:"HostName"`
			Addresses  []string `xml:"HostAddress"`
			UserGroups []string `xml:"UserGroup"`
		} `xml:"HostEntry"`
	} `xml:"ServerList"`
}

// Parse extracts HostName and HostAddress only. Nonempty UserGroup is rejected
// because omitting it could change which VPN group a connection authenticates to.
func Parse(source string, data []byte) (Profile, error) {
	if strings.TrimSpace(source) == "" {
		return Profile{}, fmt.Errorf("Cisco profile 缺少来源路径")
	}
	if len(data) > MaxProfileBytes {
		return Profile{}, fmt.Errorf("Cisco profile %q 超过 %d 字节限制", source, MaxProfileBytes)
	}
	decoder := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	var document xmlProfile
	for {
		token, err := decoder.Token()
		if err != nil {
			return Profile{}, fmt.Errorf("解析 Cisco profile %q: %w", source, err)
		}
		switch value := token.(type) {
		case xml.StartElement:
			if value.Name.Local != "AnyConnectProfile" {
				return Profile{}, fmt.Errorf("Cisco profile %q 根元素必须为 AnyConnectProfile", source)
			}
			if err := decoder.DecodeElement(&document, &value); err != nil {
				return Profile{}, fmt.Errorf("解析 Cisco profile %q: %w", source, err)
			}
			goto decoded
		case xml.CharData:
			if strings.TrimSpace(string(value)) != "" {
				return Profile{}, fmt.Errorf("Cisco profile %q 根元素前存在无效内容", source)
			}
		case xml.Directive:
			return Profile{}, fmt.Errorf("Cisco profile %q 不支持 XML 指令或 DTD", source)
		case xml.ProcInst:
			if value.Target != "xml" {
				return Profile{}, fmt.Errorf("Cisco profile %q 不支持 XML 处理指令", source)
			}
		}
	}

decoded:
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Profile{}, fmt.Errorf("解析 Cisco profile %q 尾部: %w", source, err)
		}
		switch value := token.(type) {
		case xml.Comment:
		case xml.CharData:
			if strings.TrimSpace(string(value)) != "" {
				return Profile{}, fmt.Errorf("Cisco profile %q 根元素后存在无效内容", source)
			}
		default:
			return Profile{}, fmt.Errorf("Cisco profile %q 根元素后存在其他 XML 内容", source)
		}
	}
	if len(document.ServerLists) != 1 {
		return Profile{}, fmt.Errorf("Cisco profile %q 必须包含一个 ServerList", source)
	}
	profile := Profile{Source: source, Entries: []Entry{}}
	for index, host := range document.ServerLists[0].Entries {
		if len(host.Names) != 1 || len(host.Addresses) != 1 {
			return Profile{}, fmt.Errorf("Cisco profile %q HostEntry %d 必须各有一个 HostName 和 HostAddress", source, index+1)
		}
		for _, group := range host.UserGroups {
			if strings.TrimSpace(group) != "" {
				return Profile{}, fmt.Errorf("Cisco profile %q HostEntry %d 包含 UserGroup，当前不支持同步该认证组，未导入任何节点", source, index+1)
			}
		}
		entry, err := normalizeEntry(Entry{Name: host.Names[0], Server: host.Addresses[0]})
		if err != nil {
			return Profile{}, fmt.Errorf("Cisco profile %q HostEntry %d: %w", source, index+1, err)
		}
		profile.Entries = append(profile.Entries, entry)
	}
	return profile, nil
}

func normalizeEntry(entry Entry) (Entry, error) {
	entry.Name = strings.TrimSpace(entry.Name)
	entry.Server = strings.TrimSpace(entry.Server)
	if entry.Name == "" || entry.Server == "" {
		return Entry{}, fmt.Errorf("HostName 和 HostAddress 不能为空")
	}
	if strings.IndexFunc(entry.Name, unicode.IsControl) >= 0 || strings.IndexFunc(entry.Server, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return Entry{}, fmt.Errorf("HostName 或 HostAddress 含有无效空白或控制字符")
	}
	address := entry.Server
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Fragment != "" {
		return Entry{}, fmt.Errorf("HostAddress 必须是有效主机、主机端口或 HTTP(S) URL，且不能携带凭据或片段")
	}
	return entry, nil
}

// Plan compares only the supplied sources. Unlisted means absent from this
// selection, not previously imported or safe to delete. ISP nodes stay protected.
// A new name whose address is already used by a current node or by an earlier
// new name is not offered: only the address is sent when connecting, so it would
// be the same line under another name (config also merges such duplicates on load).
func Plan(current []config.VPNSite, profiles []Profile) (Preview, error) {
	preview := Preview{Sources: []string{}, Added: []Change{}, Updated: []Change{}, Unlisted: []config.VPNSite{}, Protected: []Change{}}
	if len(profiles) == 0 {
		return Preview{}, fmt.Errorf("请明确选择至少一个 Cisco profile 来源")
	}
	currentByName := make(map[string]config.VPNSite, len(current))
	for _, site := range current {
		if _, exists := currentByName[site.Name]; exists {
			return Preview{}, fmt.Errorf("现有节点名称重复，无法安全同步: %q", site.Name)
		}
		currentByName[site.Name] = site
	}
	var order []string
	byName := make(map[string][]SourceEntry)
	for _, profile := range profiles {
		if strings.TrimSpace(profile.Source) == "" {
			return Preview{}, fmt.Errorf("Cisco profile 缺少来源路径")
		}
		preview.Sources = appendUnique(preview.Sources, profile.Source)
		for _, raw := range profile.Entries {
			entry, err := normalizeEntry(raw)
			if err != nil {
				return Preview{}, fmt.Errorf("Cisco profile %q: %w", profile.Source, err)
			}
			if _, exists := byName[entry.Name]; !exists {
				order = append(order, entry.Name)
			}
			option := SourceEntry{Source: profile.Source, Server: entry.Server}
			duplicate := false
			for _, existing := range byName[entry.Name] {
				if existing == option {
					duplicate = true
					break
				}
			}
			if !duplicate {
				byName[entry.Name] = append(byName[entry.Name], option)
			}
		}
	}
	var conflicts []Conflict
	for _, name := range order {
		options := byName[name]
		for _, option := range options[1:] {
			if option.Server != options[0].Server {
				conflicts = append(conflicts, Conflict{Name: name, Entries: append([]SourceEntry(nil), options...)})
				break
			}
		}
	}
	if len(conflicts) > 0 {
		return Preview{}, &ConflictError{Conflicts: conflicts}
	}
	// Imported nodes are never ISP nodes, so only ordinary current nodes count.
	var endpoints []config.VPNSite
	for _, site := range current {
		if !site.ISPProxy {
			endpoints = append(endpoints, site)
		}
	}
	for _, name := range order {
		options := byName[name]
		change := Change{Name: name, After: options[0].Server, Sources: []string{}}
		for _, option := range options {
			change.Sources = appendUnique(change.Sources, option.Source)
		}
		old, exists := currentByName[name]
		if !exists {
			candidate := config.VPNSite{Name: name, Server: change.After}
			if slices.ContainsFunc(endpoints, func(site config.VPNSite) bool { return config.SameVPNEndpoint(site, candidate) }) {
				continue
			}
			endpoints = append(endpoints, candidate)
			preview.Added = append(preview.Added, change)
			continue
		}
		change.Before = old.Server
		if old.ISPProxy {
			preview.Protected = append(preview.Protected, change)
		} else if old.Server != change.After {
			preview.Updated = append(preview.Updated, change)
		}
	}
	for _, site := range current {
		if _, exists := byName[site.Name]; !exists && !site.ISPProxy {
			preview.Unlisted = append(preview.Unlisted, site)
		}
	}
	return preview, nil
}

// Apply applies exactly the checked names from a trusted Plan result. It returns
// a copy and never removes nodes. Changes to selected current nodes invalidate
// the preview, so a stale confirmation cannot overwrite a newer user edit.
func Apply(current []config.VPNSite, preview Preview, selectedNames []string) ([]config.VPNSite, error) {
	changes := make(map[string]Change, len(preview.Added)+len(preview.Updated))
	added := make(map[string]bool, len(preview.Added))
	for _, change := range preview.Added {
		if _, exists := changes[change.Name]; exists {
			return nil, fmt.Errorf("同步预览含重复节点: %q", change.Name)
		}
		changes[change.Name], added[change.Name] = change, true
	}
	for _, change := range preview.Updated {
		if _, exists := changes[change.Name]; exists {
			return nil, fmt.Errorf("同步预览含重复节点: %q", change.Name)
		}
		changes[change.Name] = change
	}
	result := append([]config.VPNSite(nil), current...)
	selected := make(map[string]bool, len(selectedNames))
	for _, name := range selectedNames {
		if selected[name] {
			return nil, fmt.Errorf("重复选择同步节点: %q", name)
		}
		selected[name] = true
		change, exists := changes[name]
		if !exists {
			return nil, fmt.Errorf("所选节点不在新增或更新预览中: %q", name)
		}
		entry, err := normalizeEntry(Entry{Name: change.Name, Server: change.After})
		if err != nil {
			return nil, fmt.Errorf("同步预览无效: %w", err)
		}
		index := -1
		for i, site := range current {
			if site.Name == name {
				if index != -1 {
					return nil, fmt.Errorf("现有节点名称重复，无法安全同步: %q", name)
				}
				index = i
			}
		}
		if added[name] {
			if index != -1 || change.Before != "" {
				return nil, fmt.Errorf("节点 %q 的同步预览已过期，请重新预览", name)
			}
			result = append(result, config.VPNSite{Name: entry.Name, Server: entry.Server})
			continue
		}
		if index < 0 || current[index].ISPProxy || current[index].Server != change.Before {
			return nil, fmt.Errorf("节点 %q 已更改或受到 ISP 保护，请重新预览", name)
		}
		result[index].Server = entry.Server
	}
	return result, nil
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}
