package telemetry

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeVirtFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDetectLinuxVM(t *testing.T) {
	t.Run("systemd-detect-virt identifies VM", func(t *testing.T) {
		got := detectLinuxVM(linuxVirtEnv{
			detectVirtVM: func() (string, error) { return "kvm\n", nil },
		})
		if !got {
			t.Fatal("expected VM detection to return true for systemd-detect-virt=kvm")
		}
	})

	t.Run("systemd-detect-virt none on bare metal returns false", func(t *testing.T) {
		dir := t.TempDir()
		cpuinfo := filepath.Join(dir, "cpuinfo")
		writeVirtFile(t, cpuinfo, []byte("processor\t: 0\nmodel name\t: Intel(R) Xeon(R) Gold 6338\nflags\t\t: fpu vme de vmx avx2\n"))
		dmiDir := filepath.Join(dir, "dmi")
		writeVirtFile(t, filepath.Join(dmiDir, "sys_vendor"), []byte("Dell Inc.\n"))
		writeVirtFile(t, filepath.Join(dmiDir, "product_name"), []byte("PowerEdge R750\n"))

		got := detectLinuxVM(linuxVirtEnv{
			detectVirtVM: func() (string, error) { return "none\n", errors.New("exit status 1") },
			cpuinfoPath:  cpuinfo,
			dmiDir:       dmiDir,
		})
		if got {
			t.Fatal("expected bare metal host to return false")
		}
	})

	t.Run("systemd-detect-virt none overridden by cpuinfo hypervisor flag", func(t *testing.T) {
		dir := t.TempDir()
		cpuinfo := filepath.Join(dir, "cpuinfo")
		writeVirtFile(t, cpuinfo, []byte("flags\t\t: fpu vme de sse4_2 hypervisor\n"))

		got := detectLinuxVM(linuxVirtEnv{
			detectVirtVM: func() (string, error) { return "none\n", errors.New("exit status 1") },
			cpuinfoPath:  cpuinfo,
		})
		if !got {
			t.Fatal("expected hypervisor CPU flag to identify VM")
		}
	})

	t.Run("systemd-detect-virt none overridden by ARM device tree VM node", func(t *testing.T) {
		dir := t.TempDir()
		dtDir := filepath.Join(dir, "dt")
		writeVirtFile(t, filepath.Join(dtDir, "compatible"), []byte("apple,virtual-machine\x00"))

		got := detectLinuxVM(linuxVirtEnv{
			detectVirtVM:   func() (string, error) { return "none\n", errors.New("exit status 1") },
			deviceTreeDirs: []string{dtDir},
		})
		if !got {
			t.Fatal("expected ARM device-tree apple,virtual-machine to identify VM")
		}
	})

	t.Run("fallback cpuinfo hypervisor flag without systemd", func(t *testing.T) {
		dir := t.TempDir()
		cpuinfo := filepath.Join(dir, "cpuinfo")
		writeVirtFile(t, cpuinfo, []byte("model name : AMD EPYC 7763\nflags : fpu sse hypervisor avx2\n"))

		got := detectLinuxVM(linuxVirtEnv{
			detectVirtVM: func() (string, error) { return "", errors.New("not found") },
			cpuinfoPath:  cpuinfo,
		})
		if !got {
			t.Fatal("expected hypervisor flag to identify VM")
		}
	})

	t.Run("fallback physical KVM host with vmx flag is not treated as VM", func(t *testing.T) {
		dir := t.TempDir()
		cpuinfo := filepath.Join(dir, "cpuinfo")
		writeVirtFile(t, cpuinfo, []byte("model name : Intel(R) Xeon(R) E-2388G\nflags : fpu vme vmx smx avx2\n"))
		dmiDir := filepath.Join(dir, "dmi")
		writeVirtFile(t, filepath.Join(dmiDir, "sys_vendor"), []byte("Supermicro\n"))
		writeVirtFile(t, filepath.Join(dmiDir, "product_name"), []byte("X12STL-F\n"))

		got := detectLinuxVM(linuxVirtEnv{
			cpuinfoPath: cpuinfo,
			dmiDir:      dmiDir,
		})
		if got {
			t.Fatal("expected bare metal KVM host to return false")
		}
	})

	t.Run("fallback Xen DomU guest vs Xen Dom0 host", func(t *testing.T) {
		dir := t.TempDir()
		sysHyp := filepath.Join(dir, "sys_hypervisor_type")
		writeVirtFile(t, sysHyp, []byte("xen\n"))
		xenDir := filepath.Join(dir, "xen")
		xenCaps := filepath.Join(xenDir, "capabilities")
		writeVirtFile(t, xenCaps, []byte("\n"))

		if !detectLinuxVM(linuxVirtEnv{
			sysHypervisor:   sysHyp,
			xenDir:          xenDir,
			xenCapabilities: xenCaps,
		}) {
			t.Fatal("expected Xen DomU guest to return true")
		}

		writeVirtFile(t, xenCaps, []byte("control_d\n"))
		if detectLinuxVM(linuxVirtEnv{
			sysHypervisor:   sysHyp,
			xenDir:          xenDir,
			xenCapabilities: xenCaps,
		}) {
			t.Fatal("expected Xen Dom0 physical host to return false")
		}
	})

	t.Run("fallback DMI detects VM and excludes AWS metal instances", func(t *testing.T) {
		dir := t.TempDir()
		vmDMI := filepath.Join(dir, "vm-dmi")
		writeVirtFile(t, filepath.Join(vmDMI, "sys_vendor"), []byte("Amazon EC2\n"))
		writeVirtFile(t, filepath.Join(vmDMI, "product_name"), []byte("t4g.medium\n"))
		if !detectLinuxVM(linuxVirtEnv{dmiDir: vmDMI}) {
			t.Fatal("expected AWS EC2 VM to return true")
		}

		metalDMI := filepath.Join(dir, "metal-dmi")
		writeVirtFile(t, filepath.Join(metalDMI, "sys_vendor"), []byte("Amazon EC2\n"))
		writeVirtFile(t, filepath.Join(metalDMI, "product_name"), []byte("c5.metal\n"))
		if detectLinuxVM(linuxVirtEnv{dmiDir: metalDMI}) {
			t.Fatal("expected AWS .metal bare-metal instance to return false")
		}
	})

	t.Run("fallback device tree detects ARM VM and ignores Raspberry Pi", func(t *testing.T) {
		dir := t.TempDir()
		vmDT := filepath.Join(dir, "vm-dt")
		writeVirtFile(t, filepath.Join(vmDT, "compatible"), []byte("linux,dummy-virt\x00"))
		if !detectLinuxVM(linuxVirtEnv{deviceTreeDirs: []string{vmDT}}) {
			t.Fatal("expected linux,dummy-virt to return true")
		}

		piDT := filepath.Join(dir, "pi-dt")
		writeVirtFile(t, filepath.Join(piDT, "compatible"), []byte("raspberrypi,5-model-b\x00brcm,bcm2712\x00"))
		if detectLinuxVM(linuxVirtEnv{deviceTreeDirs: []string{piDT}}) {
			t.Fatal("expected Raspberry Pi bare metal to return false")
		}
	})
}
