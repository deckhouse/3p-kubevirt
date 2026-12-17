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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"libvirt.org/go/libvirt"

	v1 "kubevirt.io/api/core/v1"

	"kubevirt.io/kubevirt/pkg/virt-launcher/virtwrap/api"
)

func guestFS(mountpoint, name string, aliases ...string) libvirt.DomainGuestInfoFileSystem {
	fs := libvirt.DomainGuestInfoFileSystem{MountPoint: mountpoint, Name: name}
	for _, alias := range aliases {
		fs.Disks = append(fs.Disks, libvirt.DomainGuestInfoFileSystemDisk{Alias: alias})
	}
	return fs
}

var _ = Describe("Freezing the filesystems of disks", func() {
	targets := map[string]struct{}{"sdb": {}}

	// This layout covers different FS scenarios: two partitions and a bind mount on one disk, LVM and md RAID on
	// two disks each.
	layout := []libvirt.DomainGuestInfoFileSystem{
		guestFS("/", "sda1", "sda"),
		guestFS("/p1", "sdh1", "sdb"),
		guestFS("/p2", "sdh2", "sdb"),
		guestFS("/p1bind", "sdh1", "sdb"),
		guestFS("/md", "md0", "sdc", "sdd"),
		guestFS("/lv1", "dm-0", "sde"),
		guestFS("/lv2", "dm-1", "sde", "sdf"),
		guestFS("/snap/core", "loop0"),
	}

	DescribeTable("planDiskFreeze", func(filesystems []libvirt.DomainGuestInfoFileSystem, targets map[string]struct{}, expected diskFreezePlan) {
		Expect(planDiskFreeze(filesystems, targets)).To(Equal(expected))
	},
		Entry("freezes the filesystems of the disk and counts a bind mount once", layout, targets,
			diskFreezePlan{mountpoints: []string{"/p1", "/p2", "/p1bind"}, filesystems: 2}),
		Entry("freezes all when another logical volume of the disk also uses another disk", layout, map[string]struct{}{"sde": {}},
			diskFreezePlan{reason: v1.FreezeScopeReasonFilesystemSpansOtherDisks}),
		Entry("freezes all when a filesystem of the disk also uses another disk", layout, map[string]struct{}{"sdc": {}},
			diskFreezePlan{reason: v1.FreezeScopeReasonFilesystemSpansOtherDisks}),
		Entry("freezes the filesystems of a set of disks that holds all their disks", layout, map[string]struct{}{"sdc": {}, "sdd": {}},
			diskFreezePlan{mountpoints: []string{"/md"}, filesystems: 1}),
		Entry("freezes all when no filesystem is on the disk", layout, map[string]struct{}{"sdg": {}},
			diskFreezePlan{reason: v1.FreezeScopeReasonFilesystemNotFound}),
		Entry("freezes all when a filesystem of the disk has a disk libvirt did not resolve",
			[]libvirt.DomainGuestInfoFileSystem{guestFS("/data", "sdb1", "sdb", "")}, targets,
			diskFreezePlan{reason: v1.FreezeScopeReasonFilesystemSpansOtherDisks}),
		Entry("freezes all when the guest agent reports no disks",
			[]libvirt.DomainGuestInfoFileSystem{guestFS("/", "sda1"), guestFS("/data", "sdb1")}, targets,
			diskFreezePlan{reason: v1.FreezeScopeReasonFilesystemDisksUnknown}),
	)

	Context("diskTargets", func() {
		spec := &api.DomainSpec{}
		spec.Devices.Disks = []api.Disk{
			{Target: api.DiskTarget{Device: "sda"}, Alias: api.NewUserDefinedAlias("root")},
			{Target: api.DiskTarget{Device: "sdb"}, Alias: api.NewUserDefinedAlias("data")},
			{Target: api.DiskTarget{Device: "sdc"}},
		}

		It("returns the targets of the named disks", func() {
			Expect(diskTargets(spec, []string{"data"})).To(Equal(map[string]struct{}{"sdb": {}}))
		})

		It("fails on a disk that is not attached", func() {
			_, err := diskTargets(spec, []string{"data", "gone"})
			Expect(err).To(MatchError(ContainSubstring(`disk "gone" is not attached`)))
		})
	})
})
