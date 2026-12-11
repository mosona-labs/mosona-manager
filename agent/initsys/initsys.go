package initsys

import (
	"errors"
	"os"
	"os/exec"
)

const (
	Systemd = "systemd"
	OpenRC  = "openrc"
)

// DetectLinux returns the init system that manages services on this Linux host.
func DetectLinux() (string, error) {
	return detectLinux(os.Stat, exec.LookPath)
}

func detectLinux(stat func(string) (os.FileInfo, error), lookPath func(string) (string, error)) (string, error) {
	if fi, err := stat("/run/systemd/system"); err == nil && fi.IsDir() {
		return Systemd, nil
	}
	if _, err := lookPath("rc-service"); err == nil {
		return OpenRC, nil
	}
	if _, err := stat("/sbin/rc-service"); err == nil {
		return OpenRC, nil
	}
	return "", errors.New("unsupported init system: neither systemd nor OpenRC detected")
}
