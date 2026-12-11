package _type

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestServerStatusTypeCPUStealJSONOptionality(t *testing.T) {
	t.Run("omits cpu_steal when nil", func(t *testing.T) {
		raw, err := json.Marshal(ServerStatusType{CPU: 25.5})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"cpu_steal"`) {
			t.Fatalf("expected cpu_steal to be omitted, got %s", raw)
		}

		var decoded ServerStatusType
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.CPUSteal != nil {
			t.Fatalf("decoded CPUSteal = %v, want nil", *decoded.CPUSteal)
		}
	})

	t.Run("preserves zero cpu_steal when non-nil", func(t *testing.T) {
		zero := 0.0
		raw, err := json.Marshal(ServerStatusType{CPU: 25.5, CPUSteal: &zero})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"cpu_steal":0`) {
			t.Fatalf("expected cpu_steal:0 in JSON, got %s", raw)
		}

		var decoded ServerStatusType
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.CPUSteal == nil || *decoded.CPUSteal != 0 {
			t.Fatalf("decoded CPUSteal = %v, want non-nil 0", decoded.CPUSteal)
		}
	})

	t.Run("unmarshals ssh probe json with and without cpu_steal", func(t *testing.T) {
		var vm ServerStatusType
		if err := json.Unmarshal([]byte(`{"cpu": 42.10, "cpu_steal": 1.25}`), &vm); err != nil {
			t.Fatal(err)
		}
		if vm.CPUSteal == nil || *vm.CPUSteal != 1.25 {
			t.Fatalf("vm CPUSteal = %v, want 1.25", vm.CPUSteal)
		}

		var physical ServerStatusType
		if err := json.Unmarshal([]byte(`{"cpu": 42.10}`), &physical); err != nil {
			t.Fatal(err)
		}
		if physical.CPUSteal != nil {
			t.Fatalf("physical CPUSteal = %v, want nil", *physical.CPUSteal)
		}
	})

	t.Run("ServerChartStatusType omits nil and keeps zero", func(t *testing.T) {
		rawNil, err := json.Marshal(ServerChartStatusType{CPU: 10})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(rawNil), `"cpu_steal"`) {
			t.Fatalf("expected chart cpu_steal to be omitted, got %s", rawNil)
		}

		zero := 0.0
		rawZero, err := json.Marshal(ServerChartStatusType{CPU: 10, CPUSteal: &zero})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(rawZero), `"cpu_steal":0`) {
			t.Fatalf("expected chart cpu_steal:0 in JSON, got %s", rawZero)
		}
	})
}
