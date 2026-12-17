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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	"libvirt.org/go/libvirt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "kubevirt.io/api/core/v1"

	"kubevirt.io/kubevirt/pkg/virt-launcher/metadata"
	agentpoller "kubevirt.io/kubevirt/pkg/virt-launcher/virtwrap/agent-poller"
	"kubevirt.io/kubevirt/pkg/virt-launcher/virtwrap/cli"
)

var _ = Describe("FSFreeze", func() {
	var (
		ctrl          *gomock.Controller
		mockConn      *cli.MockConnection
		mockDomain    *cli.MockVirDomain
		manager       *StorageManager
		metadataCache *metadata.Cache
	)

	const (
		testVmName           = "testvmi"
		testNamespace        = "testnamespace"
		expectedThawedOutput = `{"return":"thawed"}`
		expectedFrozenOutput = `{"return":"frozen"}`
	)

	var testDomainName string

	newVMI := func(namespace, name string) *v1.VirtualMachineInstance {
		return &v1.VirtualMachineInstance{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: namespace,
				UID:       "test-uid",
			},
		}
	}

	BeforeEach(func() {
		ctrl = gomock.NewController(GinkgoT())
		mockConn = cli.NewMockConnection(ctrl)
		mockDomain = cli.NewMockVirDomain(ctrl)
		metadataCache = metadata.NewCache()
		manager = NewStorageManager(mockConn, metadataCache, nil)
		testDomainName = fmt.Sprintf("%s_%s", testNamespace, testVmName)
	})

	AfterEach(func() {
		ctrl.Finish()
	})

	It("should freeze a VirtualMachineInstance", func() {
		vmi := newVMI(testNamespace, testVmName)

		mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedThawedOutput, nil)
		mockConn.EXPECT().LookupDomainByName(testDomainName).Return(mockDomain, nil).Times(1)
		mockDomain.EXPECT().Free().Times(1)
		mockDomain.EXPECT().FSFreeze(nil, uint32(0)).Times(1)

		Expect(manager.FreezeVMI(vmi, 0, nil)).To(Equal(&v1.FreezeResult{Scope: v1.FreezeScopeAll}))
	})

	It("should return the result of the freeze that holds a frozen VirtualMachineInstance", func() {
		vmi := newVMI(testNamespace, testVmName)

		mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedThawedOutput, nil)
		mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedFrozenOutput, nil).Times(2)
		mockConn.EXPECT().LookupDomainByName(testDomainName).Return(mockDomain, nil).Times(2)
		mockDomain.EXPECT().Free().Times(2)
		mockDomain.EXPECT().FSFreeze(nil, uint32(0)).Times(1)
		mockDomain.EXPECT().FSThaw(nil, uint32(0)).Times(1)
		mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedFrozenOutput, nil)

		Expect(manager.FreezeVMI(vmi, 0, nil)).To(Equal(&v1.FreezeResult{Scope: v1.FreezeScopeAll}))
		Expect(manager.FreezeVMI(vmi, 0, nil)).To(Equal(&v1.FreezeResult{Scope: v1.FreezeScopeAll}))

		Expect(manager.UnfreezeVMI(vmi)).To(Succeed())
		Expect(manager.FreezeVMI(vmi, 0, nil)).To(BeNil())
	})

	It("should fail a freeze of disks when the guest is frozen by a freeze whose result is unknown", func() {
		vmi := newVMI(testNamespace, testVmName)

		mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedFrozenOutput, nil).Times(2)

		_, err := manager.FreezeVMI(vmi, 0, []string{"data"})
		Expect(err).To(MatchError(ContainSubstring("already frozen by a freeze whose result is unknown")))
		Expect(manager.FreezeVMI(vmi, 0, nil)).To(BeNil())
	})

	Context("freezing the filesystems of disks", func() {
		var (
			domainXML = `<domain type="kvm"><name>` + testDomainName + `</name><devices>` +
				`<disk type="block" device="disk"><target dev="sda" bus="scsi"/><alias name="ua-root"/></disk>` +
				`<disk type="block" device="disk"><target dev="sdb" bus="scsi"/><alias name="ua-data"/></disk>` +
				`<disk type="block" device="disk"><target dev="sdc" bus="scsi"/><alias name="ua-extra"/></disk>` +
				`</devices></domain>`
			freezeList = `{"arguments":{"mountpoints":["/data","/logs"]},"execute":"guest-fsfreeze-freeze-list"}`
		)

		expectGuestFilesystems := func(filesystems ...libvirt.DomainGuestInfoFileSystem) {
			mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedThawedOutput, nil)
			mockConn.EXPECT().LookupDomainByName(testDomainName).Return(mockDomain, nil)
			mockDomain.EXPECT().Free()
			mockDomain.EXPECT().GetXMLDesc(libvirt.DomainXMLFlags(0)).Return(domainXML, nil)
			mockDomain.EXPECT().GetGuestInfo(libvirt.DOMAIN_GUEST_INFO_FILESYSTEM, uint32(0)).Return(&libvirt.DomainGuestInfo{FileSystems: filesystems}, nil)
		}

		It("should freeze only the filesystems of the disk", func() {
			vmi := newVMI(testNamespace, testVmName)
			expectGuestFilesystems(guestFS("/", "sda1", "sda"), guestFS("/data", "sdb1", "sdb"), guestFS("/logs", "sdb2", "sdb"))
			mockConn.EXPECT().QemuAgentCommandBlock(freezeList, testDomainName).Return(`{"return":2}`, nil)

			Expect(manager.FreezeVMI(vmi, 0, []string{"data"})).To(Equal(&v1.FreezeResult{Scope: v1.FreezeScopeDisks}))
		})

		It("should freeze all filesystems when a filesystem of the disk also uses another disk", func() {
			vmi := newVMI(testNamespace, testVmName)
			expectGuestFilesystems(guestFS("/", "sda1", "sda"), guestFS("/data", "md0", "sdb", "sdc"))
			mockDomain.EXPECT().FSFreeze(nil, uint32(0))

			Expect(manager.FreezeVMI(vmi, 0, []string{"data"})).To(Equal(&v1.FreezeResult{
				Scope:  v1.FreezeScopeAll,
				Reason: v1.FreezeScopeReasonFilesystemSpansOtherDisks,
			}))
		})

		It("should freeze all filesystems when the guest agent froze fewer than chosen", func() {
			vmi := newVMI(testNamespace, testVmName)
			expectGuestFilesystems(guestFS("/", "sda1", "sda"), guestFS("/data", "sdb1", "sdb"), guestFS("/logs", "sdb2", "sdb"))
			mockConn.EXPECT().QemuAgentCommandBlock(freezeList, testDomainName).Return(`{"return":1}`, nil)
			mockDomain.EXPECT().FSThaw(nil, uint32(0))
			mockDomain.EXPECT().FSFreeze(nil, uint32(0))

			Expect(manager.FreezeVMI(vmi, 0, []string{"data"})).To(Equal(&v1.FreezeResult{
				Scope:  v1.FreezeScopeAll,
				Reason: v1.FreezeScopeReasonFilesystemsChanged,
			}))
		})

		It("should fail to freeze a disk that is not attached", func() {
			vmi := newVMI(testNamespace, testVmName)
			mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedThawedOutput, nil)
			mockConn.EXPECT().LookupDomainByName(testDomainName).Return(mockDomain, nil)
			mockDomain.EXPECT().Free()
			mockDomain.EXPECT().GetXMLDesc(libvirt.DomainXMLFlags(0)).Return(domainXML, nil)

			_, err := manager.FreezeVMI(vmi, 0, []string{"gone"})
			Expect(err).To(MatchError(ContainSubstring(`disk "gone" is not attached`)))
		})
	})

	It("should fail freeze a VirtualMachineInstance during migration", func() {
		vmi := newVMI(testNamespace, testVmName)
		now := metav1.Now()
		migrationMetadata, _ := metadataCache.Migration.Load()
		migrationMetadata.StartTimestamp = &now
		metadataCache.Migration.Store(migrationMetadata)

		_, err := manager.FreezeVMI(vmi, 0, nil)
		Expect(err).To(MatchError(ContainSubstring("VMI is currently during migration")))
	})

	It("should unfreeze a VirtualMachineInstance", func() {
		vmi := newVMI(testNamespace, testVmName)

		mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedFrozenOutput, nil)
		mockConn.EXPECT().LookupDomainByName(testDomainName).Return(mockDomain, nil).Times(1)
		mockDomain.EXPECT().Free().Times(1)
		mockDomain.EXPECT().FSThaw(nil, uint32(0)).Times(1)

		Expect(manager.UnfreezeVMI(vmi)).To(Succeed())
	})

	It("should automatically unfreeze after a timeout a frozen VirtualMachineInstance", func() {
		vmi := newVMI(testNamespace, testVmName)

		mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedThawedOutput, nil)
		mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedFrozenOutput, nil)
		mockConn.EXPECT().LookupDomainByName(testDomainName).Return(mockDomain, nil).Times(2)
		mockDomain.EXPECT().Free().Times(2)
		mockDomain.EXPECT().FSFreeze(nil, uint32(0)).Times(1)
		mockDomain.EXPECT().FSThaw(nil, uint32(0)).Times(1)

		var unfreezeTimeout time.Duration = 3 * time.Second
		_, err := manager.FreezeVMI(vmi, int32(unfreezeTimeout.Seconds()), nil)
		Expect(err).ToNot(HaveOccurred())
		// wait for the unfreeze timeout
		time.Sleep(unfreezeTimeout + 2*time.Second)
	})

	It("should freeze and unfreeze a VirtualMachineInstance without a trigger to the unfreeze timeout", func() {
		vmi := newVMI(testNamespace, testVmName)

		mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedThawedOutput, nil)
		mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedFrozenOutput, nil)
		mockConn.EXPECT().LookupDomainByName(testDomainName).Return(mockDomain, nil).Times(2)
		mockDomain.EXPECT().Free().Times(2)
		mockDomain.EXPECT().FSFreeze(nil, uint32(0)).Times(1)
		mockDomain.EXPECT().FSThaw(nil, uint32(0)).Times(1)

		var unfreezeTimeout time.Duration = 3 * time.Second
		_, err := manager.FreezeVMI(vmi, int32(unfreezeTimeout.Seconds()), nil)
		Expect(err).ToNot(HaveOccurred())
		time.Sleep(time.Second)
		Expect(manager.UnfreezeVMI(vmi)).To(Succeed())
		// wait for the unfreeze timeout
		time.Sleep(unfreezeTimeout + 2*time.Second)
	})
	It("should keep the unfreeze timeout scheduled when an unfreeze fails", func() {
		vmi := newVMI(testNamespace, testVmName)

		mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedThawedOutput, nil)
		mockConn.EXPECT().QemuAgentCommand(`{"execute":"`+string(agentpoller.GetFSFreezeStatus)+`"}`, testDomainName).Return(expectedFrozenOutput, nil).Times(2)
		mockConn.EXPECT().LookupDomainByName(testDomainName).Return(mockDomain, nil).Times(3)
		mockDomain.EXPECT().Free().Times(3)
		mockDomain.EXPECT().FSFreeze(nil, uint32(0)).Times(1)
		mockDomain.EXPECT().FSThaw(nil, uint32(0)).Return(fmt.Errorf("guest agent is not responding"))
		mockDomain.EXPECT().FSThaw(nil, uint32(0)).Return(nil)

		var unfreezeTimeout time.Duration = 3 * time.Second
		_, err := manager.FreezeVMI(vmi, int32(unfreezeTimeout.Seconds()), nil)
		Expect(err).ToNot(HaveOccurred())
		time.Sleep(time.Second)
		Expect(manager.UnfreezeVMI(vmi)).NotTo(Succeed())
		// wait for the unfreeze timeout
		time.Sleep(unfreezeTimeout + 2*time.Second)
	})
})
