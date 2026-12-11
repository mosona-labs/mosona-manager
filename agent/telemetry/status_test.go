package telemetry

import (
	"math"
	"mosona-manager/agent/types"
	"testing"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/vmihailenco/msgpack/v5"
)

func TestCalculateCPUUsageIncludesStealOnLinux(t *testing.T) {
	t1 := cpu.TimesStat{
		User:      100,
		System:    50,
		Idle:      800,
		Iowait:    20,
		Steal:     30,
		Guest:     10,
		GuestNice: 5,
	}
	t2 := cpu.TimesStat{
		User:      130, // +30
		System:    60,  // +10
		Idle:      845, // +45
		Iowait:    25,  // +5
		Steal:     40,  // +10
		Guest:     20,  // excluded from total on linux (already in User)
		GuestNice: 10,  // excluded from total on linux (already in Nice)
	}
	// total delta = 30+10+45+5+10 = 100, busy delta = 30+10+10 = 50, steal delta = 10
	cpuPct, stealPct := calculateCPUUsage(t1, t2, "linux")
	if math.Abs(cpuPct-50.0) > 1e-9 {
		t.Fatalf("cpuPct = %v, want 50", cpuPct)
	}
	if math.Abs(stealPct-10.0) > 1e-9 {
		t.Fatalf("stealPct = %v, want 10", stealPct)
	}
}

func TestCalculateCPUUsageHandlesZeroAndNegativeDeltas(t *testing.T) {
	t1 := cpu.TimesStat{User: 100, Idle: 200, Steal: 10}
	t2 := cpu.TimesStat{User: 100, Idle: 200, Steal: 10}
	cpuPct, stealPct := calculateCPUUsage(t1, t2, "linux")
	if cpuPct != 0 || stealPct != 0 {
		t.Fatalf("zero delta got cpu=%v steal=%v, want 0, 0", cpuPct, stealPct)
	}

	t3 := cpu.TimesStat{User: 120, Idle: 280, Steal: 5}
	cpuPct, stealPct = calculateCPUUsage(t1, t3, "linux")
	if stealPct != 0 {
		t.Fatalf("negative steal delta got steal=%v, want 0", stealPct)
	}
	if cpuPct <= 0 {
		t.Fatalf("expected positive cpuPct, got %v", cpuPct)
	}
}

func TestMonitorSampleCPUOmitsStealOnPhysicalMachine(t *testing.T) {
	samples := []cpu.TimesStat{
		{User: 10, Idle: 90, Steal: 0},
		{User: 30, Idle: 170, Steal: 0},
	}
	idx := 0
	m := &Monitor{
		reportCPUSteal: false,
		cpuSampleWait:  0,
		cpuTimes: func(bool) ([]cpu.TimesStat, error) {
			s := samples[idx]
			idx++
			return []cpu.TimesStat{s}, nil
		},
	}

	cpuPct, steal := m.sampleCPU()
	if math.Abs(cpuPct-20.0) > 1e-9 {
		t.Fatalf("cpuPct = %v, want 20", cpuPct)
	}
	if steal != nil {
		t.Fatalf("steal = %v, want nil on physical machine", *steal)
	}
}

func TestMonitorSampleCPUReportsZeroAndPositiveStealOnVM(t *testing.T) {
	t.Run("zero steal on VM is still reported", func(t *testing.T) {
		samples := []cpu.TimesStat{
			{User: 10, Idle: 90, Steal: 5},
			{User: 30, Idle: 170, Steal: 5},
		}
		idx := 0
		m := &Monitor{
			reportCPUSteal: true,
			cpuSampleWait:  0,
			cpuTimes: func(bool) ([]cpu.TimesStat, error) {
				s := samples[idx]
				idx++
				return []cpu.TimesStat{s}, nil
			},
		}

		cpuPct, steal := m.sampleCPU()
		if math.Abs(cpuPct-20.0) > 1e-9 {
			t.Fatalf("cpuPct = %v, want 20", cpuPct)
		}
		if steal == nil || *steal != 0 {
			t.Fatalf("steal = %v, want non-nil 0", steal)
		}
	})

	t.Run("positive steal on VM is reported", func(t *testing.T) {
		samples := []cpu.TimesStat{
			{User: 10, Idle: 90, Steal: 0},
			{User: 30, Idle: 165, Steal: 5},
		}
		idx := 0
		m := &Monitor{
			reportCPUSteal: true,
			cpuSampleWait:  0,
			cpuTimes: func(bool) ([]cpu.TimesStat, error) {
				s := samples[idx]
				idx++
				return []cpu.TimesStat{s}, nil
			},
		}

		cpuPct, steal := m.sampleCPU()
		if math.Abs(cpuPct-25.0) > 1e-9 {
			t.Fatalf("cpuPct = %v, want 25", cpuPct)
		}
		if steal == nil || math.Abs(*steal-5.0) > 1e-9 {
			t.Fatalf("steal = %v, want 5", steal)
		}
	})
}

func TestAgentStatusMsgpackCPUStealOptionality(t *testing.T) {
	t.Run("nil cpu_steal is omitted from msgpack", func(t *testing.T) {
		raw, err := msgpack.Marshal(&types.Status{CPU: 12.5})
		if err != nil {
			t.Fatal(err)
		}
		var asMap map[string]any
		if err := msgpack.Unmarshal(raw, &asMap); err != nil {
			t.Fatal(err)
		}
		if _, exists := asMap["cpu_steal"]; exists {
			t.Fatalf("expected cpu_steal to be omitted, got %#v", asMap)
		}
		var decoded types.Status
		if err := msgpack.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.CPUSteal != nil {
			t.Fatalf("decoded CPUSteal = %v, want nil", *decoded.CPUSteal)
		}
	})

	t.Run("zero cpu_steal pointer is preserved in msgpack", func(t *testing.T) {
		zero := 0.0
		raw, err := msgpack.Marshal(&types.Status{CPU: 12.5, CPUSteal: &zero})
		if err != nil {
			t.Fatal(err)
		}
		var asMap map[string]any
		if err := msgpack.Unmarshal(raw, &asMap); err != nil {
			t.Fatal(err)
		}
		if _, exists := asMap["cpu_steal"]; !exists {
			t.Fatalf("expected cpu_steal to be present for zero pointer, got %#v", asMap)
		}
		var decoded types.Status
		if err := msgpack.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.CPUSteal == nil || *decoded.CPUSteal != 0 {
			t.Fatalf("decoded CPUSteal = %v, want non-nil 0", decoded.CPUSteal)
		}
	})
}
