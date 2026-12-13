package dashboard

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/user/anyconnect-split/internal/config"
)

type Action string

const (
	ActionDisconnect           Action = "disconnect"
	ActionReconnect            Action = "reconnect"
	ActionSelectSite           Action = "select_site"
	ActionMeasureSites         Action = "measure_sites"
	ActionSetSplitMode         Action = "set_split_mode"
	ActionAddForeignDomain     Action = "add_foreign_domain"
	ActionAddForeignSite       Action = "add_foreign_site"
	ActionAddForeignCIDR       Action = "add_foreign_cidr"
	ActionRemoveForeignDomain  Action = "remove_foreign_domain"
	ActionRemoveForeignCIDR    Action = "remove_foreign_cidr"
	ActionAddDomesticDomain    Action = "add_domestic_domain"
	ActionAddDomesticCIDR      Action = "add_domestic_cidr"
	ActionRemoveDomesticDomain Action = "remove_domestic_domain"
	ActionRemoveDomesticCIDR   Action = "remove_domestic_cidr"
	ActionViewLog              Action = "view_log"
	ActionSyncProfiles         Action = "sync_profiles"
	ActionDiagnostics          Action = "diagnostics"
	ActionToggleAutoStart      Action = "toggle_autostart"
	ActionContactAuthor        Action = "contact_author"
	ActionQuit                 Action = "quit"
)

type SiteDetail struct {
	Name           string   `json:"name"`
	SameEntryNames []string `json:"same_entry_names"`
	// LatencyMS 是最近一次实测的连接延迟（毫秒）；0 表示还没测过。
	LatencyMS int64 `json:"latency_ms,omitempty"`
	// LatencyMeasuredAt 是最近一次测量的时间，界面据此提示数据新旧。
	LatencyMeasuredAt time.Time `json:"latency_measured_at,omitempty"`
	// LatencyUnreachable 表示最近一次测速没有连上该节点的服务器。
	LatencyUnreachable bool `json:"latency_unreachable,omitempty"`
}

type Snapshot struct {
	Sites               []string     `json:"sites"`
	SiteDetails         []SiteDetail `json:"site_details"`
	State               string       `json:"state"`
	Phase               string       `json:"phase"`
	ErrorCode           string       `json:"error_code"`
	ErrorAction         string       `json:"error_action"`
	ConnectionBusy      bool         `json:"connection_busy"`
	CanDisconnect       bool         `json:"can_disconnect"`
	StatusText          string       `json:"status_text"`
	CurrentSite         string       `json:"current_site"`
	ConnectedAt         time.Time    `json:"connected_at"`
	SplitTunnelEnabled  bool         `json:"split_tunnel_enabled"`
	SplitMode           string       `json:"split_mode"`
	AutoStartEnabled    bool         `json:"auto_start_enabled"`
	Backend             string       `json:"backend"`
	RouteCount          int          `json:"route_count"`
	OriginalGateway     string       `json:"original_gateway"`
	OriginalInterface   int          `json:"original_interface"`
	OriginalIPv6Gateway string       `json:"original_ipv6_gateway"`
	OriginalIPv6IfIndex int          `json:"original_ipv6_interface_index"`
	IPv6SplitEnabled    bool         `json:"ipv6_split_enabled"`
	LastError           string       `json:"last_error"`
	NetworkHealth       string       `json:"network_health"`
	MaintenanceBusy     bool         `json:"maintenance_busy"`
	MaintenanceMessage  string       `json:"maintenance_message"`
	ForeignDomains      []string     `json:"foreign_domains"`
	ForeignCIDRs        []string     `json:"foreign_cidrs"`
	DomesticDomains     []string     `json:"domestic_domains"`
	DomesticCIDRs       []string     `json:"domestic_cidrs"`
	// OpenRulesRequest 是托盘“添加分流规则…”发出的一次性请求编号。管理台看到
	// 新编号、且请求时间足够新时打开规则窗口；旧请求只记录编号，不会重复弹窗。
	OpenRulesRequest   string    `json:"open_rules_request,omitempty"`
	OpenRulesRequestAt time.Time `json:"open_rules_request_at,omitempty"`
	UpdatedAt          time.Time `json:"updated_at"`

	WebsiteGroups     []config.WebsiteGroup `json:"website_groups"`
	WhitelistStatus   string                `json:"whitelist_status"`
	WhitelistMessage  string                `json:"whitelist_message"`
	WhitelistRevision uint64                `json:"whitelist_revision"`
}

type Command struct {
	Action    Action    `json:"action"`
	Enabled   *bool     `json:"enabled,omitempty"`
	Value     *string   `json:"value,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type Store struct {
	dir string
}

func NewStore(dir string) *Store {
	return &Store{dir: dir}
}

func (s *Store) SnapshotPath() string {
	return filepath.Join(s.dir, "dashboard-state.json")
}

func (s *Store) CommandDir() string {
	return filepath.Join(s.dir, "dashboard-commands")
}

func (s *Store) WriteSnapshot(snapshot Snapshot) error {
	if snapshot.UpdatedAt.IsZero() {
		snapshot.UpdatedAt = time.Now()
	}
	if err := os.MkdirAll(s.dir, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.SnapshotPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, s.SnapshotPath())
}

func (s *Store) WriteCommand(command Command) error {
	if err := command.Validate(); err != nil {
		return err
	}
	if command.CreatedAt.IsZero() {
		command.CreatedAt = time.Now()
	}
	if err := os.MkdirAll(s.CommandDir(), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(command, "", "  ")
	if err != nil {
		return err
	}
	// 目录通知可能在文件刚创建时就唤醒读端。完整写入后再发布 .json。
	tmp, err := os.CreateTemp(s.CommandDir(), fmt.Sprintf("%d-%s-*.tmp", command.CreatedAt.UnixNano(), command.Action))
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), strings.TrimSuffix(tmp.Name(), ".tmp")+".json")
}

func (s *Store) ConsumeCommands() ([]Command, error) {
	return s.consumeCommands(os.ReadFile)
}

func (s *Store) consumeCommands(readFile func(string) ([]byte, error)) ([]Command, error) {
	entries, err := os.ReadDir(s.CommandDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	var commands []Command
	var blocked error
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			continue
		}
		path := filepath.Join(s.CommandDir(), entry.Name())
		data, readErr := readFile(path)
		// 重命名通知可能先于 Windows 释放写端句柄。读失败时保留原件，
		// 下轮从这里继续；确认删除后才交给调用方，防止重复执行。
		if readErr == nil {
			readErr = os.Remove(path)
		}
		if readErr != nil {
			switch {
			case errors.Is(readErr, os.ErrNotExist):
				continue
			case errors.Is(readErr, os.ErrPermission):
				// 无权限的旧文件不能一直挡住后续退出命令。
				blocked = readErr
				continue
			default:
				return commands, readErr
			}
		}
		var command Command
		if err := json.Unmarshal(data, &command); err != nil {
			continue
		}
		if err := command.Validate(); err != nil {
			continue
		}
		commands = append(commands, command)
	}
	return commands, blocked
}

func (c Command) Validate() error {
	switch c.Action {
	case ActionDisconnect, ActionReconnect, ActionMeasureSites,
		ActionViewLog, ActionSyncProfiles, ActionDiagnostics, ActionContactAuthor, ActionQuit:
		return nil
	case ActionToggleAutoStart:
		if c.Enabled == nil {
			return fmt.Errorf("%s command requires enabled value", c.Action)
		}
		return nil
	case ActionSetSplitMode:
		if c.Value == nil {
			return fmt.Errorf("%s command requires value", c.Action)
		}
		if _, ok := config.NormalizeSplitMode(*c.Value); !ok {
			return fmt.Errorf("%s command has unsupported value %q", c.Action, *c.Value)
		}
		return nil
	case ActionAddForeignSite:
		if c.Value == nil {
			return fmt.Errorf("%s command requires value", c.Action)
		}
		if _, ok := config.FindWebsiteGroup(*c.Value); !ok {
			return fmt.Errorf("unsupported website group")
		}
		return nil
	case ActionAddForeignDomain, ActionAddDomesticDomain:
		return c.validateRuleValue(config.RuleDomain)
	case ActionAddForeignCIDR, ActionAddDomesticCIDR:
		return c.validateRuleValue(config.RuleCIDR)
	case ActionSelectSite, ActionRemoveForeignDomain, ActionRemoveForeignCIDR, ActionRemoveDomesticDomain, ActionRemoveDomesticCIDR:
		// 删除只要求非空：名单里可能有旧版本写入、现在已不合法的条目，仍要能删掉。
		if c.Value == nil || strings.TrimSpace(*c.Value) == "" {
			return fmt.Errorf("%s command requires value", c.Action)
		}
		return nil
	default:
		return fmt.Errorf("unknown dashboard action: %s", c.Action)
	}
}

// validateRuleValue 要求添加命令的值和命令类型一致：域名命令不能带 IP，
// IP/CIDR 命令不能带域名。
func (c Command) validateRuleValue(want config.RuleKind) error {
	if c.Value == nil {
		return fmt.Errorf("%s command requires value", c.Action)
	}
	kind, _, err := config.ParseRuleTarget(*c.Value)
	if err != nil {
		return fmt.Errorf("%s command has invalid value: %w", c.Action, err)
	}
	if kind != want {
		return fmt.Errorf("%s command value has the wrong rule type", c.Action)
	}
	return nil
}
