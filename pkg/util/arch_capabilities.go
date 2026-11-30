package util

// archCapabilitiesCPUFeatures are the CPU features derived from the IA32_ARCH_CAPABILITIES MSR.
// QEMU 10.1 and newer leave them out of the host CPU model on AMD, so the node labeller does not publish
// them as node labels, while QEMU still provides them when a guest asks for them explicitly.
// The list mirrors ArchCapabilitiesCPUFeatures of the virtualization module API.
var archCapabilitiesCPUFeatures = map[string]struct{}{
	"arch-capabilities":  {},
	"rdctl-no":           {},
	"ibrs-all":           {},
	"rsba":               {},
	"skip-l1dfl-vmentry": {},
	"ssb-no":             {},
	"mds-no":             {},
	"pschange-mc-no":     {},
	"tsx-ctrl":           {},
	"taa-no":             {},
	"fb-clear":           {},
	"gds-no":             {},
	"rfds-no":            {},
	"rfds-clear":         {},
}

// IsArchCapabilitiesCPUFeature reports whether the CPU feature is derived from the IA32_ARCH_CAPABILITIES MSR.
func IsArchCapabilitiesCPUFeature(name string) bool {
	_, ok := archCapabilitiesCPUFeatures[name]
	return ok
}
