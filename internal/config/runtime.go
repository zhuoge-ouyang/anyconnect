package config

import (
	"slices"
	"sync"
)

// Runtime serializes configuration updates and publishes detached snapshots.
// Update callbacks must not call Runtime methods while holding the update lock.
type Runtime struct {
	mu    sync.RWMutex
	value *Config
	save  func(*Config) error
}

func NewRuntime(cfg *Config) *Runtime {
	return newRuntime(cfg, (*Config).Save)
}

func newRuntime(cfg *Config, save func(*Config) error) *Runtime {
	return &Runtime{value: cloneConfig(cfg), save: save}
}

func (r *Runtime) Snapshot() *Config {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return cloneConfig(r.value)
}

// Update persists a complete candidate before making it visible to readers.
// A failed mutation or save leaves the previous configuration unchanged.
func (r *Runtime) Update(mutate func(*Config) error) error {
	return r.update(mutate, true)
}

// UpdateRuntime publishes transient state without changing the saved preferences.
func (r *Runtime) UpdateRuntime(mutate func(*Config) error) error {
	return r.update(mutate, false)
}

func (r *Runtime) update(mutate func(*Config) error, persist bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	candidate := cloneConfig(r.value)
	if err := mutate(candidate); err != nil {
		return err
	}
	if persist {
		if err := r.save(candidate); err != nil {
			return err
		}
	}
	// Do not publish slice or pointer aliases retained by the callback.
	r.value = cloneConfig(candidate)
	return nil
}

func cloneConfig(cfg *Config) *Config {
	copy := *cfg
	copy.DomesticDomains = slices.Clone(cfg.DomesticDomains)
	copy.RemovedDefaultDomesticDomains = slices.Clone(cfg.RemovedDefaultDomesticDomains)
	copy.DomesticCIDRs = slices.Clone(cfg.DomesticCIDRs)
	copy.ForeignDomains = slices.Clone(cfg.ForeignDomains)
	copy.ForeignCIDRs = slices.Clone(cfg.ForeignCIDRs)
	copy.VPNSites = slices.Clone(cfg.VPNSites)
	// ISPProxyConfig contains only value fields, so the struct copy owns it too.
	return &copy
}
