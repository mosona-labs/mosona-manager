//go:build linux

package telemetry

import (
	"context"
	"os/exec"
	"time"
)

func shouldReportCPUSteal() bool {
	return detectLinuxVM(linuxVirtEnv{
		detectVirtVM:    runSystemdDetectVirtVM,
		cpuinfoPath:     "/proc/cpuinfo",
		sysHypervisor:   "/sys/hypervisor/type",
		xenDir:          "/proc/xen",
		xenCapabilities: "/proc/xen/capabilities",
		dmiDir:          "/sys/class/dmi/id",
		deviceTreeDirs: []string{
			"/proc/device-tree",
			"/sys/firmware/devicetree/base",
		},
	})
}

func runSystemdDetectVirtVM() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "systemd-detect-virt", "--vm")
	out, err := cmd.Output()
	return string(out), err
}
