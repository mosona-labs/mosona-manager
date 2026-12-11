package telemetry

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
)

type linuxVirtEnv struct {
	detectVirtVM    func() (string, error)
	cpuinfoPath     string
	sysHypervisor   string
	xenDir          string
	xenCapabilities string
	dmiDir          string
	deviceTreeDirs  []string
}

var (
	cpuinfoVMSignatures = []string{
		"qemu virtual cpu",
		"common kvm processor",
		"common 32-bit kvm processor",
		"kvmkvmkvm",
		"vmwarevmware",
		"xenvmmxenvmm",
		"microsoft hv",
		"bhyve bhyve",
	}

	dmiVMSignatures = []string{
		"qemu",
		"kvm",
		"bochs",
		"vmware",
		"virtualbox",
		"innotek",
		"xen",
		"parallels",
		"bhyve",
		"virtual machine",
		"hyper-v",
		"openstack",
		"kubevirt",
		"amazon ec2",
		"google compute engine",
		"alibaba cloud ecs",
		"tencent cloud cvm",
		"digitalocean",
		"standard pc (i440fx",
		"standard pc (q35",
		"cloud hypervisor",
		"firecracker",
		"apple virtualization",
		"vserver",
	}

	dmiFiles = []string{
		"sys_vendor",
		"product_name",
		"board_vendor",
		"bios_vendor",
		"chassis_vendor",
		"product_version",
	}

	deviceTreeVMSignatures = []string{
		"linux,dummy-virt",
		"qemu",
		"vmware",
		"xen",
		"apple,virtual-machine",
	}
)

func detectLinuxVM(env linuxVirtEnv) bool {
	if env.detectVirtVM != nil {
		out, err := env.detectVirtVM()
		virt := strings.ToLower(strings.TrimSpace(out))
		if err == nil && virt != "" && virt != "none" {
			return true
		}
		if virt == "none" {
			// systemd-detect-virt explicitly reported bare metal. Only override
			// on hardware-backed hypervisor indicators (CPUID flag / DT node).
			return cpuinfoHasHypervisorFlag(env.cpuinfoPath) ||
				deviceTreeIndicatesVM(env.deviceTreeDirs)
		}
	}

	if cpuinfoIndicatesVM(env.cpuinfoPath) {
		return true
	}

	if xenOrHypervisorGuest(env.sysHypervisor, env.xenDir, env.xenCapabilities) {
		return true
	}

	if dmiIndicatesVM(env.dmiDir) {
		return true
	}

	if deviceTreeIndicatesVM(env.deviceTreeDirs) {
		return true
	}

	return false
}

func cpuinfoHasHypervisorFlag(path string) bool {
	if path == "" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if key != "flags" && key != "features" {
			continue
		}
		for _, flag := range strings.Fields(strings.ToLower(val)) {
			if flag == "hypervisor" {
				return true
			}
		}
	}
	return false
}

func cpuinfoIndicatesVM(path string) bool {
	if path == "" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.ToLower(strings.TrimSpace(val))
		switch key {
		case "flags", "features":
			for _, flag := range strings.Fields(val) {
				if flag == "hypervisor" {
					return true
				}
			}
		case "model name", "vendor_id":
			for _, sig := range cpuinfoVMSignatures {
				if strings.Contains(val, sig) {
					return true
				}
			}
		}
	}
	return false
}

func isXenDom0(capabilitiesPath string) bool {
	if capabilitiesPath == "" {
		return false
	}
	b, err := os.ReadFile(capabilitiesPath)
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(b)), "control_d")
}

func xenOrHypervisorGuest(sysHypervisorPath, xenDir, xenCapabilitiesPath string) bool {
	if sysHypervisorPath != "" {
		if b, err := os.ReadFile(sysHypervisorPath); err == nil {
			if strings.TrimSpace(string(b)) != "" {
				return !isXenDom0(xenCapabilitiesPath)
			}
		}
	}
	if xenDir != "" {
		if info, err := os.Stat(xenDir); err == nil && info.IsDir() {
			return !isXenDom0(xenCapabilitiesPath)
		}
	}
	return false
}

func dmiIndicatesVM(dmiDir string) bool {
	if dmiDir == "" {
		return false
	}
	if b, err := os.ReadFile(filepath.Join(dmiDir, "product_name")); err == nil {
		if strings.Contains(strings.ToLower(string(b)), ".metal") {
			return false
		}
	}
	for _, name := range dmiFiles {
		b, err := os.ReadFile(filepath.Join(dmiDir, name))
		if err != nil {
			continue
		}
		val := strings.ToLower(strings.TrimSpace(string(b)))
		if val == "" {
			continue
		}
		for _, sig := range dmiVMSignatures {
			if strings.Contains(val, sig) {
				return true
			}
		}
	}
	return false
}

func deviceTreeIndicatesVM(dirs []string) bool {
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(dir, "hypervisor", "compatible")); err == nil {
			cleaned := strings.TrimSpace(string(bytes.ReplaceAll(b, []byte{0}, []byte{' '})))
			if cleaned != "" {
				return true
			}
		}
		if b, err := os.ReadFile(filepath.Join(dir, "compatible")); err == nil {
			val := strings.ToLower(strings.TrimSpace(string(bytes.ReplaceAll(b, []byte{0}, []byte{' '}))))
			for _, sig := range deviceTreeVMSignatures {
				if strings.Contains(val, sig) {
					return true
				}
			}
		}
	}
	return false
}
