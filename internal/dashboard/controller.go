package dashboard

import (
	"encoding/json"
	"log"
	"os"
	"time"
)

// commandLogf 记录每条管理台命令从哪个通道送达（pipe / file），回归时据此确认
// 管理台走的是命名管道还是回退的文件通道。只记动作名，不记域名、IP 等参数值。
// 测试里替换它来断言来源。
var commandLogf = log.Printf

type Actions struct {
	OnDisconnect           func()
	OnReconnect            func()
	OnSelectSite           func(name string)
	OnMeasureSites         func()
	OnSetSplitMode         func(mode string)
	OnAddForeignDomain     func(value string)
	OnAddForeignSite       func(value string)
	OnAddForeignCIDR       func(value string)
	OnRemoveForeignDomain  func(value string)
	OnRemoveForeignCIDR    func(value string)
	OnAddDomesticDomain    func(value string)
	OnAddDomesticCIDR      func(value string)
	OnRemoveDomesticDomain func(value string)
	OnRemoveDomesticCIDR   func(value string)
	OnViewLog              func()
	OnSyncProfiles         func()
	OnDiagnostics          func()
	OnToggleAutoStart      func(enabled bool)
	OnContactAuthor        func()
	OnQuit                 func()
}

type Controller struct {
	store     *Store
	actions   Actions
	snapshots *snapshotHub
}

func NewController(store *Store, actions Actions) *Controller {
	return &Controller{store: store, actions: actions, snapshots: newSnapshotHub()}
}

func (c *Controller) UpdateSnapshot(snapshot Snapshot) error {
	if snapshot.UpdatedAt.IsZero() {
		snapshot.UpdatedAt = time.Now()
	}
	if err := c.store.WriteSnapshot(snapshot); err != nil {
		return err
	}
	// 文件写成功之后再把同一份快照推给已连接的管理台。
	c.publishSnapshot(snapshot)
	return nil
}

func (c *Controller) ReadSnapshot() (Snapshot, error) {
	data, err := os.ReadFile(c.store.SnapshotPath())
	if err != nil {
		return Snapshot{}, err
	}
	var snapshot Snapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

func (c *Controller) ProcessPendingCommands() error {
	commands, err := c.store.ConsumeCommands()
	if err != nil {
		return err
	}
	for _, command := range commands {
		c.dispatchFrom("file", command)
	}
	return nil
}

// dispatchFrom 记录命令来源后再执行。channel 为 "pipe" 或 "file"。
func (c *Controller) dispatchFrom(channel string, command Command) {
	commandLogf("Dashboard command received via %s: %s", channel, command.Action)
	c.dispatch(command)
}

func (c *Controller) dispatch(command Command) {
	switch command.Action {
	case ActionDisconnect:
		if c.actions.OnDisconnect != nil {
			c.actions.OnDisconnect()
		}
	case ActionReconnect:
		if c.actions.OnReconnect != nil {
			c.actions.OnReconnect()
		}
	case ActionSelectSite:
		if c.actions.OnSelectSite != nil && command.Value != nil {
			c.actions.OnSelectSite(*command.Value)
		}
	case ActionMeasureSites:
		if c.actions.OnMeasureSites != nil {
			c.actions.OnMeasureSites()
		}
	case ActionSetSplitMode:
		if c.actions.OnSetSplitMode != nil && command.Value != nil {
			c.actions.OnSetSplitMode(*command.Value)
		}
	case ActionAddForeignSite:
		if c.actions.OnAddForeignSite != nil && command.Value != nil {
			c.actions.OnAddForeignSite(*command.Value)
		}
	case ActionAddForeignDomain:
		if c.actions.OnAddForeignDomain != nil && command.Value != nil {
			c.actions.OnAddForeignDomain(*command.Value)
		}
	case ActionAddForeignCIDR:
		if c.actions.OnAddForeignCIDR != nil && command.Value != nil {
			c.actions.OnAddForeignCIDR(*command.Value)
		}
	case ActionRemoveForeignDomain:
		if c.actions.OnRemoveForeignDomain != nil && command.Value != nil {
			c.actions.OnRemoveForeignDomain(*command.Value)
		}
	case ActionRemoveForeignCIDR:
		if c.actions.OnRemoveForeignCIDR != nil && command.Value != nil {
			c.actions.OnRemoveForeignCIDR(*command.Value)
		}
	case ActionAddDomesticDomain:
		if c.actions.OnAddDomesticDomain != nil && command.Value != nil {
			c.actions.OnAddDomesticDomain(*command.Value)
		}
	case ActionAddDomesticCIDR:
		if c.actions.OnAddDomesticCIDR != nil && command.Value != nil {
			c.actions.OnAddDomesticCIDR(*command.Value)
		}
	case ActionRemoveDomesticDomain:
		if c.actions.OnRemoveDomesticDomain != nil && command.Value != nil {
			c.actions.OnRemoveDomesticDomain(*command.Value)
		}
	case ActionRemoveDomesticCIDR:
		if c.actions.OnRemoveDomesticCIDR != nil && command.Value != nil {
			c.actions.OnRemoveDomesticCIDR(*command.Value)
		}
	case ActionViewLog:
		if c.actions.OnViewLog != nil {
			c.actions.OnViewLog()
		}
	case ActionSyncProfiles:
		if c.actions.OnSyncProfiles != nil {
			c.actions.OnSyncProfiles()
		}
	case ActionDiagnostics:
		if c.actions.OnDiagnostics != nil {
			c.actions.OnDiagnostics()
		}
	case ActionToggleAutoStart:
		if c.actions.OnToggleAutoStart != nil && command.Enabled != nil {
			c.actions.OnToggleAutoStart(*command.Enabled)
		}
	case ActionContactAuthor:
		if c.actions.OnContactAuthor != nil {
			c.actions.OnContactAuthor()
		}
	case ActionQuit:
		if c.actions.OnQuit != nil {
			c.actions.OnQuit()
		}
	}
}
