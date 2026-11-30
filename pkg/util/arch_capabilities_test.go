package util

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("arch-capabilities CPU features", func() {
	DescribeTable("recognizes the features derived from the IA32_ARCH_CAPABILITIES MSR", func(name string, expected bool) {
		Expect(IsArchCapabilitiesCPUFeature(name)).To(Equal(expected))
	},
		Entry("arch-capabilities", "arch-capabilities", true),
		Entry("mds-no", "mds-no", true),
		Entry("gds-no", "gds-no", true),
		Entry("rfds-no", "rfds-no", true),
		Entry("skip-l1dfl-vmentry", "skip-l1dfl-vmentry", true),
		Entry("avx2", "avx2", false),
		Entry("spec-ctrl", "spec-ctrl", false),
		Entry("an empty name", "", false),
	)
})
