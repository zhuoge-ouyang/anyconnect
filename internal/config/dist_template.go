package config

import (
	"fmt"
	"os"
	"strings"
)

// 内置名单在仓库里只有一份：本包里的 builtInDomesticDomainGroups /
// builtInForeignDomainGroups。configs/config.dist.yaml 中那两段由下面的渲染函数
// 生成，测试会比对，改了代码忘了同步会直接失败。
//
//	go test ./internal/config -run TestDistTemplateListsMatchBuiltInDefaults -update
//
// 这样就不用再手工维护“Go 代码一份、发布模板一份”的两份名单了。
const (
	// DistDomesticListPath 是国内域名名单在发布模板里的位置。
	DistDomesticListPath = "../../configs/config.dist.yaml"
	// distBlockBegin 与 distBlockEnd 是生成块的边界标记。标记必须独占一行。
	distBlockBegin = "# >>> 以下名单由 internal/config 生成，请勿手工修改"
	distBlockEnd   = "# <<< 生成名单结束"
)

// RenderDistListsTemplate 返回发布模板里需要生成的各段文本（含首尾标记）。
// 返回 map 的键是名单的顶层键名，方便更新时按段落替换。
func RenderDistListsTemplate() map[string]string {
	return map[string]string{
		"domestic_domain_exceptions": renderDistDomainBlock("domestic_domain_exceptions", builtInDomesticDomainGroups),
		"foreign_domain_exceptions":  renderDistDomainBlock("foreign_domain_exceptions", builtInForeignDomainGroups),
		"foreign_ip_exceptions":      renderDistCIDRBlock("foreign_ip_exceptions", builtInForeignCIDRGroups),
	}
}

// renderDistCIDRBlock 与 renderDistDomainBlock 相同，只是条目按 CIDR 规范化。
func renderDistCIDRBlock(key string, groups []CIDRGroup) string {
	var b strings.Builder
	b.WriteString(distBlockBegin)
	b.WriteString("（go test ./internal/config -run TestDistTemplateListsMatchBuiltInDefaults -update）")
	b.WriteString("\n")
	b.WriteString(key)
	b.WriteString(":\n")
	for _, group := range groups {
		if len(group.CIDRs) == 0 {
			continue
		}
		fmt.Fprintf(&b, "  # %s\n", group.Name)
		for _, raw := range group.CIDRs {
			cidr, _ := canonicalCIDR(raw)
			fmt.Fprintf(&b, "  - %q\n", cidr)
		}
	}
	b.WriteString(distBlockEnd)
	b.WriteString("\n")
	return b.String()
}

func renderDistDomainBlock(key string, groups []DomainGroup) string {
	var b strings.Builder
	b.WriteString(distBlockBegin)
	b.WriteString("（go test ./internal/config -run TestDistTemplateListsMatchBuiltInDefaults -update）")
	b.WriteString("\n")
	b.WriteString(key)
	b.WriteString(":\n")
	for _, group := range groups {
		if len(group.Domains) == 0 {
			continue
		}
		fmt.Fprintf(&b, "  # %s\n", group.Name)
		for _, domain := range group.Domains {
			fmt.Fprintf(&b, "  - %q\n", NormalizeDomain(domain))
		}
	}
	b.WriteString(distBlockEnd)
	b.WriteString("\n")
	return b.String()
}

// DistTemplateDrift 报告发布模板里与代码不一致的名单段落，返回每段的可读差异。
// 没有差异时返回空切片。
func DistTemplateDrift(template string) []string {
	template = strings.ReplaceAll(template, "\r\n", "\n")
	drift := make([]string, 0, 2)
	for key, want := range RenderDistListsTemplate() {
		got, ok := extractDistBlock(template, key)
		if !ok {
			drift = append(drift, fmt.Sprintf("%s：发布模板里缺少生成块的边界标记", key))
			continue
		}
		if got != want {
			drift = append(drift, fmt.Sprintf("%s：发布模板与内置名单不一致（运行 -update 重新生成）", key))
		}
	}
	return drift
}

// ApplyDistTemplate 用代码里的名单重写发布模板的两段，返回新内容。
func ApplyDistTemplate(template string) (string, error) {
	crlf := strings.Contains(template, "\r\n")
	updated := strings.ReplaceAll(template, "\r\n", "\n")
	for key, block := range RenderDistListsTemplate() {
		got, ok := extractDistBlock(updated, key)
		if !ok {
			return "", fmt.Errorf("%s：发布模板里缺少 %q 或 %q 边界标记", key, distBlockBegin, distBlockEnd)
		}
		updated = strings.Replace(updated, got, block, 1)
	}
	if crlf {
		updated = strings.ReplaceAll(updated, "\n", "\r\n")
	}
	return updated, nil
}

// extractDistBlock 取出某个名单键对应的整段（从开始标记到结束标记下一行）。
func extractDistBlock(template, key string) (string, bool) {
	marker := distBlockBegin
	searchFrom := 0
	for {
		start := strings.Index(template[searchFrom:], marker)
		if start < 0 {
			return "", false
		}
		start += searchFrom
		end := strings.Index(template[start:], distBlockEnd)
		if end < 0 {
			return "", false
		}
		end += start + len(distBlockEnd)
		// 结束标记后面通常还有一个换行，一起替换掉，避免重复留空行。
		if end < len(template) && template[end] == '\n' {
			end++
		}
		block := template[start:end]
		// 同一段里必须紧跟对应的键名，避免把前一段误认成这一段。
		if strings.Contains(block, "\n"+key+":\n") {
			return block, true
		}
		searchFrom = end
	}
}

// WriteDistTemplate 读文件、套用代码里的名单、写回。供测试的 -update 使用。
func WriteDistTemplate(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	updated, err := ApplyDistTemplate(string(data))
	if err != nil {
		return err
	}
	if updated == string(data) {
		return nil
	}
	return os.WriteFile(path, []byte(updated), 0644)
}
