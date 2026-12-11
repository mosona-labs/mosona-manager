//go:build !linux

package telemetry

// shouldReportCPUSteal returns false on platforms whose OS CPU time counters
// do not expose hypervisor steal time (e.g. macOS, Windows).
func shouldReportCPUSteal() bool {
	return false
}
