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
	"fmt"
	"os/exec"
	"time"

	v1 "kubevirt.io/api/core/v1"
	"kubevirt.io/client-go/log"

	"libvirt.org/go/libvirt"

	"kubevirt.io/kubevirt/pkg/tpm"
	"kubevirt.io/kubevirt/pkg/util"
	agentpoller "kubevirt.io/kubevirt/pkg/virt-launcher/virtwrap/agent-poller"
	api "kubevirt.io/kubevirt/pkg/virt-launcher/virtwrap/api"
	"kubevirt.io/kubevirt/pkg/virt-launcher/virtwrap/cli"
	virtwraputil "kubevirt.io/kubevirt/pkg/virt-launcher/virtwrap/util"
)

func (m *StorageManager) FreezeVMI(vmi *v1.VirtualMachineInstance, unfreezeTimeoutSeconds int32, disks []string) (*v1.FreezeResult, error) {
	if m.MigrationInProgress() {
		return nil, fmt.Errorf("failed to freeze VMI, VMI is currently during migration")
	}
	domainName := api.VMINamespaceKeyFunc(vmi)
	safetyUnfreezeTimeout := time.Duration(unfreezeTimeoutSeconds) * time.Second

	fsfreezeStatus, err := m.getParsedFSStatus(domainName)
	if err != nil {
		log.Log.Errorf("failed to get fs status before freeze vmi %s, %s", vmi.Name, err.Error())
		return nil, err
	}

	// idempotent - prevent failure in case fs is already frozen
	if fsfreezeStatus == api.FSFrozen {
		result := m.getFreezeResult()
		// A request for disks fails without the result of the freeze that holds the guest, as an empty
		// result reads as a freeze of all filesystems.
		if result == nil && len(disks) > 0 {
			return nil, fmt.Errorf("the guest filesystems are already frozen by a freeze whose result is unknown")
		}
		return result, nil
	}

	// The fsfreeze doesn't apply to the TPM, so we can at least do a fsync to the state
	// directory to ensure data integrity. This explicit sync ensures that pending
	// writes to the swtpm backing files are flushed to disk.
	if tpm.HasPersistentDevice(&vmi.Spec) {
		cmd := exec.Command("/usr/bin/sync", util.PathForSwtpm(vmi))
		out, err := cmd.CombinedOutput()
		if err != nil {
			log.Log.Errorf("fsync error to TPM state directory: %s, output: %s", err.Error(), out)
			return nil, err
		}
	}

	domain, err := m.virConn.LookupDomainByName(domainName)
	if err != nil {
		log.Log.Errorf("Domain lookup failed: %v", err)
		return nil, err
	}
	defer domain.Free()

	// A failed freeze may leave some filesystems frozen, and what it froze is unknown.
	m.setFreezeResult(nil)
	result, err := m.freezeDomain(vmi, domain, domainName, disks)
	if err != nil {
		log.Log.Errorf("Failed to freeze vmi, %s", err.Error())
		return nil, err
	}
	m.setFreezeResult(result)

	m.cancelSafetyUnfreeze()
	if safetyUnfreezeTimeout != 0 {
		go m.scheduleSafetyVMIUnfreeze(vmi, safetyUnfreezeTimeout)
	}
	return result, nil
}

// freezeDomain freezes the filesystems of the named disks when they can be frozen apart from the others,
// and all filesystems otherwise.
func (m *StorageManager) freezeDomain(vmi *v1.VirtualMachineInstance, domain cli.VirDomain, domainName string, disks []string) (*v1.FreezeResult, error) {
	freezeAll := func(reason v1.FreezeScopeReason) (*v1.FreezeResult, error) {
		if err := domain.FSFreeze(nil, 0); err != nil {
			return nil, err
		}
		return &v1.FreezeResult{Scope: v1.FreezeScopeAll, Reason: reason}, nil
	}

	if len(disks) == 0 {
		return freezeAll("")
	}

	spec, err := virtwraputil.GetDomainSpecWithRuntimeInfo(domain)
	if err != nil {
		return nil, err
	}
	targets, err := diskTargets(spec, disks)
	if err != nil {
		return nil, err
	}

	guestInfo, err := domain.GetGuestInfo(libvirt.DOMAIN_GUEST_INFO_FILESYSTEM, 0)
	if err != nil {
		log.Log.Object(vmi).Reason(err).Warning("Failed to get the guest filesystems, freezing all of them")
		return freezeAll(v1.FreezeScopeReasonFilesystemDisksUnknown)
	}

	plan := planDiskFreeze(guestInfo.FileSystems, targets)
	if len(plan.mountpoints) == 0 {
		log.Log.Object(vmi).Infof("Freezing all filesystems instead of the disks %v: %s", disks, plan.reason)
		return freezeAll(plan.reason)
	}

	frozen, err := m.freezeMountpoints(domainName, plan.mountpoints)
	if err != nil {
		return nil, err
	}
	if frozen != plan.filesystems {
		log.Log.Object(vmi).Warningf("Froze %d filesystems of %v instead of %d, freezing all of them", frozen, plan.mountpoints, plan.filesystems)
		if err := domain.FSThaw(nil, 0); err != nil {
			return nil, err
		}
		return freezeAll(v1.FreezeScopeReasonFilesystemsChanged)
	}

	log.Log.Object(vmi).Infof("Froze the filesystems %v of the disks %v", plan.mountpoints, disks)
	return &v1.FreezeResult{Scope: v1.FreezeScopeDisks}, nil
}

// UnfreezeVMI cancels the safety unfreeze only after the guest is known to be thawed.
func (m *StorageManager) UnfreezeVMI(vmi *v1.VirtualMachineInstance) error {
	domainName := api.VMINamespaceKeyFunc(vmi)
	fsfreezeStatus, err := m.getParsedFSStatus(domainName)
	if err == nil {
		// prevent initating fs thaw to prevent rerunning the thaw hook
		if fsfreezeStatus == api.FSThawed {
			m.setFreezeResult(nil)
			m.cancelSafetyUnfreeze()
			return nil
		}
	}

	domain, err := m.virConn.LookupDomainByName(domainName)
	if err != nil {
		log.Log.Errorf("Domain lookup failed: %v", err)
		return err
	}
	defer domain.Free()

	if err := domain.FSThaw(nil, 0); err != nil {
		log.Log.Errorf("Failed to unfreeze vmi, %s", err.Error())
		return err
	}
	m.setFreezeResult(nil)
	m.cancelSafetyUnfreeze()
	return nil
}

func (m *StorageManager) getFreezeResult() *v1.FreezeResult {
	m.freezeResultLock.Lock()
	defer m.freezeResultLock.Unlock()
	return m.freezeResult
}

func (m *StorageManager) setFreezeResult(result *v1.FreezeResult) {
	m.freezeResultLock.Lock()
	defer m.freezeResultLock.Unlock()
	m.freezeResult = result
}

func (m *StorageManager) scheduleSafetyVMIUnfreeze(vmi *v1.VirtualMachineInstance, unfreezeTimeout time.Duration) {
	select {
	case <-time.After(unfreezeTimeout):
		log.Log.Warningf("Unfreeze was not called for vmi %s for more then %v, initiating unfreeze",
			vmi.Name, unfreezeTimeout)
		m.UnfreezeVMI(vmi)
	case <-m.cancelSafetyUnfreezeChan:
		log.Log.V(3).Infof("Canceling scheduled Unfreeze for vmi %s", vmi.Name)
		// aborted
	}
}

func (m *StorageManager) cancelSafetyUnfreeze() {
	select {
	case m.cancelSafetyUnfreezeChan <- struct{}{}:
	default:
	}
}

func (m *StorageManager) getParsedFSStatus(domainName string) (string, error) {
	cmdResult, err := m.virConn.QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, domainName)
	if err != nil {
		return "", err
	}
	fsfreezeStatus, err := agentpoller.ParseFSFreezeStatus(cmdResult)
	if err != nil {
		return "", err
	}

	return fsfreezeStatus.Status, nil
}
