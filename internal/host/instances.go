//go:build windows

package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type InstanceRecord struct {
	PID      int    `json:"pid"`
	TargetID string `json:"targetId,omitempty"`
}

func (m *Manager) RegisterInstance(targetID string) error {
	if m == nil || m.instancesDir == "" {
		return nil
	}
	pid := m.effectivePID()
	if pid <= 0 {
		return nil
	}
	if err := os.MkdirAll(m.instancesDir, 0o700); err != nil {
		return err
	}
	rec := InstanceRecord{PID: pid, TargetID: targetID}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(m.instancesDir, strconv.Itoa(pid)+".json"), data, 0o600)
}

func (m *Manager) UnregisterInstance() error {
	if m == nil || m.instancesDir == "" {
		return nil
	}
	pid := m.effectivePID()
	if pid <= 0 {
		return nil
	}
	err := os.Remove(filepath.Join(m.instancesDir, strconv.Itoa(pid)+".json"))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (m *Manager) OtherLiveInstances() []InstanceRecord {
	if m == nil || m.instancesDir == "" {
		return nil
	}
	entries, err := os.ReadDir(m.instancesDir)
	if err != nil {
		return nil
	}
	selfPID := m.effectivePID()
	isAlive := m.isAliveFn
	if isAlive == nil {
		isAlive = IsProcessAlive
	}

	var live []InstanceRecord
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(m.instancesDir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var rec InstanceRecord
		if err := json.Unmarshal(data, &rec); err != nil || rec.PID <= 0 {
			_ = os.Remove(path)
			continue
		}
		if rec.PID == selfPID {
			continue
		}
		if !isAlive(rec.PID) {
			_ = os.Remove(path)
			continue
		}
		live = append(live, rec)
	}
	return live
}

func (m *Manager) HasOtherLiveInstances() bool {
	return len(m.OtherLiveInstances()) > 0
}

func (m *Manager) ClaimedTargetIDs() map[string]bool {
	others := m.OtherLiveInstances()
	if len(others) == 0 {
		return nil
	}
	claimed := make(map[string]bool, len(others))
	for _, rec := range others {
		if rec.TargetID != "" {
			claimed[rec.TargetID] = true
		}
	}
	return claimed
}

func (m *Manager) effectivePID() int {
	if m.selfPID > 0 {
		return m.selfPID
	}
	return os.Getpid()
}
