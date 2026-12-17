/*
 * This file is part of the KubeVirt project
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 *
 * Copyright The KubeVirt Authors.
 *
 */

package storage

import (
	"encoding/json"
	"fmt"

	"libvirt.org/go/libvirt"

	v1 "kubevirt.io/api/core/v1"

	"kubevirt.io/kubevirt/pkg/virt-launcher/virtwrap/api"
)

// diskFreezePlan contains either the array of mountpoints
// and a count of filesystems to freeze or a reason why we should
// fall back to freeze all filesystems.
//
// Note: bind mounts of the one filesystem count once to match the guest agent response.
type diskFreezePlan struct {
	mountpoints []string
	filesystems int
	reason      v1.FreezeScopeReason
}

// diskTargets returns the domain targets (sda, vdb, ...) of the named VMI disks.
func diskTargets(spec *api.DomainSpec, names []string) (map[string]struct{}, error) {
	byName := make(map[string]string, len(spec.Devices.Disks))
	for _, disk := range spec.Devices.Disks {
		if disk.Alias != nil {
			byName[disk.Alias.GetName()] = disk.Target.Device
		}
	}

	targets := make(map[string]struct{}, len(names))
	for _, name := range names {
		target, ok := byName[name]
		if !ok || target == "" {
			return nil, fmt.Errorf("disk %q is not attached to the domain", name)
		}
		targets[target] = struct{}{}
	}

	return targets, nil
}

// planDiskFreeze picks the guest filesystems that use only specified target disks.
// Other variations of filesystem and used disks are considered as unexpected, and
// we should fall back to freeze all filesystems with the explanation.
func planDiskFreeze(filesystems []libvirt.DomainGuestInfoFileSystem, targets map[string]struct{}) diskFreezePlan {
	anyAlias := false
	for _, fs := range filesystems {
		for _, disk := range fs.Disks {
			if disk.Alias != "" {
				anyAlias = true
			}
		}
	}
	if !anyAlias {
		return diskFreezePlan{reason: v1.FreezeScopeReasonFilesystemDisksUnknown}
	}

	var plan diskFreezePlan
	names := map[string]struct{}{}
	for _, fs := range filesystems {
		onTargets, onOthers := false, false
		for _, disk := range fs.Disks {
			if _, ok := targets[disk.Alias]; ok {
				onTargets = true
			} else {
				onOthers = true
			}
		}
		if !onTargets {
			continue
		}
		if onOthers {
			return diskFreezePlan{reason: v1.FreezeScopeReasonFilesystemSpansOtherDisks}
		}

		plan.mountpoints = append(plan.mountpoints, fs.MountPoint)
		names[fs.Name] = struct{}{}
	}

	if len(plan.mountpoints) == 0 {
		return diskFreezePlan{reason: v1.FreezeScopeReasonFilesystemNotFound}
	}
	plan.filesystems = len(names)

	return plan
}

// freezeMountpoints sends a command to qemu guest agent to freeze the listed guest
// mountpoints. It returns the count of filesystems the guest agent froze.
func (m *StorageManager) freezeMountpoints(domainName string, mountpoints []string) (int, error) {
	cmd, err := json.Marshal(map[string]any{
		"execute":   "guest-fsfreeze-freeze-list",
		"arguments": map[string]any{"mountpoints": mountpoints},
	})
	if err != nil {
		return 0, err
	}

	out, err := m.virConn.QemuAgentCommandBlock(string(cmd), domainName)
	if err != nil {
		return 0, err
	}

	var result struct {
		Return int `json:"return"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		return 0, fmt.Errorf("failed to parse the guest agent freeze response %q: %w", out, err)
	}

	return result.Return, nil
}
