package tun

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

const (
	directCIDRRuleSet    = "direct-cidrs"
	directDomainRuleSet  = "direct-domains"
	foreignCIDRRuleSet   = "foreign-cidrs"
	foreignDomainRuleSet = "foreign-domains"
)

type ruleSetFile struct {
	path string
	data []byte
}

// Domain and address lists use separate files so a DNS routing rule never
// inherits response-IP filtering from a CIDR rule set.
func buildRuleSetFiles(dir string, opts ConfigOptions) ([]ruleSetFile, error) {
	var files []ruleSetFile
	for _, list := range []struct {
		tag, field string
		values     []string
	}{
		{directCIDRRuleSet, "ip_cidr", opts.DirectCIDRs},
		{directDomainRuleSet, "domain_suffix", opts.DirectDomains},
		{foreignCIDRRuleSet, "ip_cidr", opts.ForeignCIDRs},
		{foreignDomainRuleSet, "domain_suffix", opts.ForeignDomains},
	} {
		values := uniqueStrings(list.values)
		for i, value := range values {
			if list.field == "ip_cidr" {
				if _, err := netip.ParsePrefix(value); err != nil {
					return nil, fmt.Errorf("invalid %s rule CIDR %q: %w", list.tag, value, err)
				}
			} else {
				values[i] = strings.TrimPrefix(value, ".")
				if values[i] == "" {
					return nil, fmt.Errorf("empty %s domain rule", list.tag)
				}
			}
		}
		rules := []map[string]any{}
		if len(values) > 0 {
			rules = append(rules, map[string]any{list.field: values})
		}
		data, err := json.MarshalIndent(map[string]any{"version": 3, "rules": rules}, "", "  ")
		if err != nil {
			return nil, err
		}
		files = append(files, ruleSetFile{path: filepath.Join(dir, list.tag+".json"), data: data})
	}
	return files, nil
}

func writeRuleSetFiles(files []ruleSetFile) error {
	for _, file := range files {
		if previous, err := os.ReadFile(file.path); err == nil && bytes.Equal(previous, file.data) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(file.path), 0755); err != nil {
			return err
		}
		if err := writeRuleSetAtomic(file.path, file.data); err != nil {
			return fmt.Errorf("write rule set %s: %w", filepath.Base(file.path), err)
		}
	}
	return nil
}

func writeRuleSetAtomic(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".rule-*.tmp")
	if err != nil {
		return err
	}
	staging := file.Name()
	defer os.Remove(staging)
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(staging, path)
}

func (s *Session) singBoxConfigOptions(directCIDRs, protectedCIDRs []string, splitEnabled bool) ConfigOptions {
	return ConfigOptions{
		InterfaceName: s.opts.InterfaceName, TunAddress: defaultTunAddress,
		LocalInterface: s.localInterfaceName, VPNInterface: s.vpnInterfaceName,
		DirectCIDRs: directCIDRs, ProtectedCIDRs: protectedCIDRs,
		DirectDomains: s.opts.DirectDomains, ForeignDomains: s.opts.ForeignDomains,
		ForeignCIDRs: s.opts.ForeignCIDRs, SplitMode: s.opts.SplitMode,
		LogLevel: s.opts.SingBoxLogLevel, SplitEnabled: splitEnabled, ISPProxy: s.opts.ISPProxy,
		RuleSetDir:     filepath.Join(s.opts.DataDir, "rules"),
		LocalDNSServer: s.resolveLocalDNSServer(),
	}
}
