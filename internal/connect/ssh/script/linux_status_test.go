package script

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const statusLoopMarker = `cpu_f="$tmpdir/cpu"`

type diskMetric struct {
	MountPoint string  `json:"mp"`
	TotalGB    float64 `json:"total_gb"`
	UsedGB     float64 `json:"used_gb"`
}

func TestDiskSpaceTaskCollectsNetworkMountsAndSkipsMalformedRows(t *testing.T) {
	binDir := t.TempDir()
	writeTestCommand(t, binDir, "timeout", "shift\nexec \"$@\"")
	writeTestCommand(t, binDir, "df", `
printf '%s\n' 'Filesystem 1-blocks Used Available Capacity Mounted on'
printf '%s\n' '/dev/root 4294967296 1073741824 3221225472 25% /'
printf '%s\n' 'server:/share 10737418240 5368709120 5368709120 50% /mnt/team "share"'
printf '%s\n' 'server:/small 1073741824 536870912 536870912 50% /mnt/small'
printf '%s\n' 'server:/bad not-a-number 1 1 1% /mnt/bad'
printf '%s\n' '/dev/boot 10737418240 1 10737418239 1% /boot'
`)

	out := filepath.Join(t.TempDir(), "disks")
	runDiskTask(t, binDir, out, false)

	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	value, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "disks=")
	if !ok {
		t.Fatalf("disk output = %q", data)
	}
	var disks []diskMetric
	if err = json.Unmarshal([]byte(value), &disks); err != nil {
		t.Fatalf("invalid disk JSON %q: %v", value, err)
	}
	if len(disks) != 2 {
		t.Fatalf("disks = %#v, want root and network mount", disks)
	}
	if disks[0].MountPoint != "/" || disks[1].MountPoint != `/mnt/team "share"` {
		t.Fatalf("mount points = %#v", disks)
	}
	if disks[1].TotalGB != 10 || disks[1].UsedGB != 5 {
		t.Fatalf("network disk = %#v", disks[1])
	}
}

func TestDiskSpaceTaskPreservesCompleteCacheWhenDFFails(t *testing.T) {
	binDir := t.TempDir()
	writeTestCommand(t, binDir, "timeout", "shift\nexec \"$@\"")
	writeTestCommand(t, binDir, "df", "exit 1")
	out := filepath.Join(t.TempDir(), "disks")
	want := "disks=[{\"mp\":\"/cached\",\"total_gb\":10,\"used_gb\":1}]\n"
	if err := os.WriteFile(out, []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}

	runDiskTask(t, binDir, out, true)

	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("cached disk output changed to %q", data)
	}
}

func TestDiskSpaceTaskUsesValidRowsWhenDFPartiallyFails(t *testing.T) {
	binDir := t.TempDir()
	writeTestCommand(t, binDir, "timeout", "shift\nexec \"$@\"")
	writeTestCommand(t, binDir, "df", `
printf '%s\n' 'df: /tmp/com.freerdp.client.cliprdr.1844137: Transport endpoint is not connected' >&2
printf '%s\n' 'Filesystem 1-blocks Used Available Capacity Mounted on'
printf '%s\n' '/dev/sda2 252786221056 150812557312 91586772992 63% /'
printf '%s\n' '/dev/sda1 794296320 9199616 785096704 2% /boot/efi'
exit 1
`)

	out := filepath.Join(t.TempDir(), "disks")
	runDiskTask(t, binDir, out, false)

	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	value, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "disks=")
	if !ok {
		t.Fatalf("disk output = %q", data)
	}
	var disks []diskMetric
	if err = json.Unmarshal([]byte(value), &disks); err != nil {
		t.Fatalf("invalid disk JSON %q: %v", value, err)
	}
	if len(disks) != 1 || disks[0].MountPoint != "/" {
		t.Fatalf("disks = %#v, want the valid root filesystem", disks)
	}
}

func TestDiskSpaceTaskPreservesCompleteCacheWhenAwkFails(t *testing.T) {
	binDir := t.TempDir()
	writeTestCommand(t, binDir, "timeout", "shift\nexec \"$@\"")
	writeTestCommand(t, binDir, "df", "exit 0")
	writeTestCommand(t, binDir, "awk", "exit 9")
	out := filepath.Join(t.TempDir(), "disks")
	want := "disks=[{\"mp\":\"/cached\",\"total_gb\":10,\"used_gb\":1}]\n"
	if err := os.WriteFile(out, []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}

	runDiskTask(t, binDir, out, true)

	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("cached disk output changed to %q", data)
	}
	if leftovers, err := filepath.Glob(out + ".next.*"); err != nil {
		t.Fatal(err)
	} else if len(leftovers) != 0 {
		t.Fatalf("partial disk files remain: %v", leftovers)
	}
}

func TestRefreshDiskSpaceTaskDoesNotDuplicateRunningCollector(t *testing.T) {
	binDir := t.TempDir()
	writeTestCommand(t, binDir, "timeout", "shift\nexec \"$@\"")
	writeTestCommand(t, binDir, "df", `
sleep 1
printf '%s\n' 'Filesystem 1-blocks Used Available Capacity Mounted on'
printf '%s\n' 'server:/share 10737418240 5368709120 5368709120 50% /mnt/network'
`)
	out := filepath.Join(t.TempDir(), "disks")
	if err := os.WriteFile(out, []byte("disks=[]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	harness := statusScriptFunctions(t) + `
disk_space_f="$1"
refresh_disk_space_task "$disk_space_f"
first_pid="$pid_dspace"
refresh_disk_space_task "$disk_space_f"
if [ "$first_pid" != "$pid_dspace" ]; then
  exit 42
fi
if [ "$(cat "$disk_space_f")" != "disks=[]" ]; then
  exit 43
fi
wait "$pid_dspace"
pid_dspace=""
if ! grep -q '"mp":"/mnt/network"' "$disk_space_f"; then
  exit 44
fi
`
	cmd := exec.Command("bash", "-c", harness, "linux-status-test", out)
	cmd.Env = testCommandEnv(binDir)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("disk task supervisor failed: %v\n%s", err, output)
	}
}

func TestRefreshDiskSpaceTaskRestartsCompletedCollector(t *testing.T) {
	binDir := t.TempDir()
	writeTestCommand(t, binDir, "timeout", "shift\nexec \"$@\"")
	writeTestCommand(t, binDir, "df", `
printf 'called\n' >> "$DF_CALLS"
printf '%s\n' 'Filesystem 1-blocks Used Available Capacity Mounted on'
`)
	tempDir := t.TempDir()
	out := filepath.Join(tempDir, "disks")
	calls := filepath.Join(tempDir, "calls")
	if err := os.WriteFile(out, []byte("disks=[]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	harness := statusScriptFunctions(t) + `
disk_space_f="$1"
refresh_disk_space_task "$disk_space_f"
attempts=0
while [ ! -f "${disk_space_f}.done" ]; do
  sleep 0.05
  attempts=$((attempts + 1))
  if [ "$attempts" -ge 40 ]; then
    exit 45
  fi
done
refresh_disk_space_task "$disk_space_f"
wait "$pid_dspace"
pid_dspace=""
`
	cmd := exec.Command("bash", "-c", harness, "linux-status-test", out)
	cmd.Env = append(testCommandEnv(binDir), "DF_CALLS="+calls)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("disk task supervisor failed: %v\n%s", err, output)
	}
	data, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), "called\n"); got != 2 {
		t.Fatalf("df calls = %d, want a new collection after completion", got)
	}
}

func TestTCPTaskCountsFilesIndividuallyWhenIPv6FilesMissing(t *testing.T) {
	dir := t.TempDir()
	printfProcNetFile(t, filepath.Join(dir, "tcp"), 2)
	printfProcNetFile(t, filepath.Join(dir, "udp"), 1)
	// tcp6/udp6 deliberately absent, as on hosts without an IPv6 stack.

	out := filepath.Join(t.TempDir(), "tcpudp")
	runTCPTask(t, t.TempDir(), out,
		"PROC_NET_TCP_FILES="+filepath.Join(dir, "tcp")+" "+filepath.Join(dir, "tcp6"),
		"PROC_NET_UDP_FILES="+filepath.Join(dir, "udp")+" "+filepath.Join(dir, "udp6"))

	assertTCPOutput(t, out, "tcp_total=2\nudp_total=1\n")
}

func TestTCPTaskWritesZeroWhenAllProcNetFilesMissing(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(t.TempDir(), "tcpudp")
	runTCPTask(t, t.TempDir(), out,
		"PROC_NET_TCP_FILES="+filepath.Join(dir, "tcp")+" "+filepath.Join(dir, "tcp6"),
		"PROC_NET_UDP_FILES="+filepath.Join(dir, "udp")+" "+filepath.Join(dir, "udp6"))

	assertTCPOutput(t, out, "tcp_total=0\nudp_total=0\n")
}

func TestTCPTaskFallsBackToZeroWhenAwkFails(t *testing.T) {
	binDir := t.TempDir()
	writeTestCommand(t, binDir, "awk", "exit 9")
	dir := t.TempDir()
	printfProcNetFile(t, filepath.Join(dir, "tcp"), 2)
	printfProcNetFile(t, filepath.Join(dir, "udp"), 1)

	out := filepath.Join(t.TempDir(), "tcpudp")
	runTCPTask(t, binDir, out,
		"PROC_NET_TCP_FILES="+filepath.Join(dir, "tcp"),
		"PROC_NET_UDP_FILES="+filepath.Join(dir, "udp"))

	assertTCPOutput(t, out, "tcp_total=0\nudp_total=0\n")
}

func TestCPUTaskReportsStealOnVMAndOmitsOnPhysicalMachine(t *testing.T) {
	dir := t.TempDir()
	statFile := filepath.Join(dir, "stat")
	writeStat := func(line string) {
		if err := os.WriteFile(statFile, []byte(line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Override sleep so the second /proc/stat sample reflects a deterministic delta:
	// user +30, nice +0, sys +10, idle +45, iowait +5, irq +0, softirq +0, steal +10 => total +100
	// cpu = (1 - 50/100)*100 = 50.00, cpu_steal = (10/100)*100 = 10.00
	binDir := t.TempDir()
	writeTestCommand(t, binDir, "sleep", `
printf '%s\n' 'cpu  130 0 60 845 25 0 0 40 0 0' > "$PROC_STAT_FILE"
`)

	t.Run("virtual machine includes cpu_steal", func(t *testing.T) {
		writeStat("cpu  100 0 50 800 20 0 0 30 0 0")
		out := filepath.Join(t.TempDir(), "cpu")
		runCPUTask(t, binDir, out,
			"PROC_STAT_FILE="+statFile,
			"CPU_INTERVAL=0",
			"REPORT_CPU_STEAL=1",
		)
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		want := "cpu=50.00\ncpu_steal=10.00\n"
		if string(data) != want {
			t.Fatalf("cpu_task output = %q, want %q", data, want)
		}
	})

	t.Run("physical machine omits cpu_steal", func(t *testing.T) {
		writeStat("cpu  100 0 50 800 20 0 0 30 0 0")
		out := filepath.Join(t.TempDir(), "cpu")
		runCPUTask(t, binDir, out,
			"PROC_STAT_FILE="+statFile,
			"CPU_INTERVAL=0",
			"REPORT_CPU_STEAL=0",
		)
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		want := "cpu=50.00\n"
		if string(data) != want {
			t.Fatalf("cpu_task output = %q, want %q", data, want)
		}
	})

	t.Run("virtual machine with zero steal delta still reports 0.00", func(t *testing.T) {
		zeroSleepBin := t.TempDir()
		writeTestCommand(t, zeroSleepBin, "sleep", `
printf '%s\n' 'cpu  130 0 60 855 25 0 0 30 0 0' > "$PROC_STAT_FILE"
`)
		writeStat("cpu  100 0 50 800 20 0 0 30 0 0")
		out := filepath.Join(t.TempDir(), "cpu")
		runCPUTask(t, zeroSleepBin, out,
			"PROC_STAT_FILE="+statFile,
			"CPU_INTERVAL=0",
			"REPORT_CPU_STEAL=1",
		)
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		want := "cpu=40.00\ncpu_steal=0.00\n"
		if string(data) != want {
			t.Fatalf("cpu_task output = %q, want %q", data, want)
		}
	})
}

func TestDetectVirtualMachine(t *testing.T) {
	baseEnv := func(dir string) []string {
		return []string{
			"PROC_CPUINFO_FILE=" + filepath.Join(dir, "cpuinfo"),
			"SYS_HYPERVISOR_TYPE_FILE=" + filepath.Join(dir, "sys_hypervisor_type"),
			"PROC_XEN_DIR=" + filepath.Join(dir, "proc_xen"),
			"PROC_XEN_CAPABILITIES_FILE=" + filepath.Join(dir, "proc_xen", "capabilities"),
			"SYS_DMI_ID_DIR=" + filepath.Join(dir, "dmi"),
			"DEVICE_TREE_DIRS=" + filepath.Join(dir, "dt"),
		}
	}
	noSystemdBinDir := func(t *testing.T) string {
		t.Helper()
		binDir := t.TempDir()
		writeTestCommand(t, binDir, "systemd-detect-virt", "exit 127")
		return binDir
	}

	t.Run("systemd-detect-virt returns kvm", func(t *testing.T) {
		dir := t.TempDir()
		binDir := t.TempDir()
		writeTestCommand(t, binDir, "systemd-detect-virt", "printf 'kvm\\n'")
		if !runDetectVM(t, binDir, baseEnv(dir)...) {
			t.Fatal("expected detect_virtual_machine to return true for kvm")
		}
	})

	t.Run("systemd-detect-virt returns none on bare metal", func(t *testing.T) {
		dir := t.TempDir()
		binDir := t.TempDir()
		writeTestCommand(t, binDir, "systemd-detect-virt", "printf 'none\\n'\nexit 1")
		if err := os.WriteFile(filepath.Join(dir, "cpuinfo"), []byte("flags : fpu vmx avx2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if runDetectVM(t, binDir, baseEnv(dir)...) {
			t.Fatal("expected detect_virtual_machine to return false on bare metal")
		}
	})

	t.Run("systemd-detect-virt none overridden by cpuinfo hypervisor flag", func(t *testing.T) {
		dir := t.TempDir()
		binDir := t.TempDir()
		writeTestCommand(t, binDir, "systemd-detect-virt", "printf 'none\\n'\nexit 1")
		if err := os.WriteFile(filepath.Join(dir, "cpuinfo"), []byte("flags : fpu sse hypervisor avx2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !runDetectVM(t, binDir, baseEnv(dir)...) {
			t.Fatal("expected hypervisor flag to override systemd-detect-virt none")
		}
	})

	t.Run("device tree detects ARM VM and ignores Raspberry Pi", func(t *testing.T) {
		vmDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(vmDir, "dt"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(vmDir, "dt", "compatible"), []byte("linux,dummy-virt\x00"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !runDetectVM(t, noSystemdBinDir(t), baseEnv(vmDir)...) {
			t.Fatal("expected linux,dummy-virt device tree to return true")
		}

		piDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(piDir, "dt"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(piDir, "dt", "compatible"), []byte("raspberrypi,5-model-b\x00"), 0o644); err != nil {
			t.Fatal(err)
		}
		if runDetectVM(t, noSystemdBinDir(t), baseEnv(piDir)...) {
			t.Fatal("expected Raspberry Pi device tree to return false")
		}
	})

	t.Run("cpuinfo hypervisor flag identifies VM without systemd", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "cpuinfo"), []byte("flags : fpu sse hypervisor avx2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !runDetectVM(t, noSystemdBinDir(t), baseEnv(dir)...) {
			t.Fatal("expected detect_virtual_machine to return true with hypervisor flag")
		}
	})

	t.Run("DMI identifies QEMU VM and excludes AWS metal", func(t *testing.T) {
		vmDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(vmDir, "dmi"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(vmDir, "dmi", "sys_vendor"), []byte("QEMU\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !runDetectVM(t, noSystemdBinDir(t), baseEnv(vmDir)...) {
			t.Fatal("expected QEMU DMI to return true")
		}

		metalDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(metalDir, "dmi"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(metalDir, "dmi", "sys_vendor"), []byte("Amazon EC2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(metalDir, "dmi", "product_name"), []byte("c5.metal\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if runDetectVM(t, noSystemdBinDir(t), baseEnv(metalDir)...) {
			t.Fatal("expected AWS .metal DMI to return false")
		}
	})

	t.Run("Xen Dom0 is treated as physical host", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "sys_hypervisor_type"), []byte("xen\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "proc_xen"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "proc_xen", "capabilities"), []byte("control_d\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if runDetectVM(t, noSystemdBinDir(t), baseEnv(dir)...) {
			t.Fatal("expected Xen Dom0 to return false")
		}
	})
}

func runCPUTask(t *testing.T, binDir, out string, env ...string) {
	t.Helper()
	harness := statusScriptFunctions(t) + `
cpu_task "$1"
`
	cmd := exec.Command("bash", "-c", harness, "linux-status-test", out)
	cmd.Env = append(testCommandEnv(binDir), env...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cpu_task failed: %v\n%s", err, output)
	}
}

func runDetectVM(t *testing.T, binDir string, env ...string) bool {
	t.Helper()
	harness := statusScriptFunctions(t) + `
if detect_virtual_machine; then
  exit 0
fi
exit 1
`
	cmd := exec.Command("bash", "-c", harness, "linux-status-test")
	cmd.Env = append(testCommandEnv(binDir), env...)
	err := cmd.Run()
	if err == nil {
		return true
	}
	if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
		return false
	}
	t.Fatalf("detect_virtual_machine failed unexpectedly: %v", err)
	return false
}

func printfProcNetFile(t *testing.T, path string, rows int) {
	t.Helper()
	contents := strings.Repeat("01: header-row\n", rows+1)
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runTCPTask(t *testing.T, binDir, out string, env ...string) {
	t.Helper()
	harness := statusScriptFunctions(t) + `
out="$1"
tcp_udp_task "$out"
`
	cmd := exec.Command("bash", "-c", harness, "linux-status-test", out)
	cmd.Env = append(testCommandEnv(binDir), env...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tcp_udp_task failed: %v\n%s", err, output)
	}
}

func assertTCPOutput(t *testing.T, out, want string) {
	t.Helper()
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("tcp_udp_task output = %q, want %q", data, want)
	}
}

func runDiskTask(t *testing.T, binDir, out string, wantError bool) {
	t.Helper()
	harness := statusScriptFunctions(t) + `
disk_space_task "$1"
`
	cmd := exec.Command("bash", "-c", harness, "linux-status-test", out)
	cmd.Env = testCommandEnv(binDir)
	output, err := cmd.CombinedOutput()
	if wantError && err == nil {
		t.Fatalf("disk task succeeded unexpectedly: %s", output)
	}
	if !wantError && err != nil {
		t.Fatalf("disk task failed: %v\n%s", err, output)
	}
}

func statusScriptFunctions(t *testing.T) string {
	t.Helper()
	contents, err := GetScript("linux_status.sh")
	if err != nil {
		t.Fatal(err)
	}
	prefix, _, ok := strings.Cut(contents, statusLoopMarker)
	if !ok {
		t.Fatalf("status loop marker %q not found", statusLoopMarker)
	}
	return prefix
}

func writeTestCommand(t *testing.T, dir, name, body string) {
	t.Helper()
	contents := "#!/bin/sh\nset -eu\n" + strings.TrimSpace(body) + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o755); err != nil {
		t.Fatal(err)
	}
}

func testCommandEnv(binDir string) []string {
	return append(os.Environ(),
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"DISK_SPACE_TIMEOUT=1",
	)
}
