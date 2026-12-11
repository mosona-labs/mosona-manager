package initsys

import (
	"errors"
	"os"
	"testing"
	"time"
)

type fakeFileInfo struct {
	isDir bool
}

func (f fakeFileInfo) Name() string       { return "fake" }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() os.FileMode  { return 0755 }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.isDir }
func (f fakeFileInfo) Sys() any           { return nil }

func TestDetectLinux(t *testing.T) {
	notFound := errors.New("not found")

	t.Run("detects systemd when /run/systemd/system is a directory", func(t *testing.T) {
		got, err := detectLinux(
			func(path string) (os.FileInfo, error) {
				if path == "/run/systemd/system" {
					return fakeFileInfo{isDir: true}, nil
				}
				return nil, notFound
			},
			func(string) (string, error) { return "/sbin/rc-service", nil },
		)
		if err != nil || got != Systemd {
			t.Fatalf("detectLinux() = (%q, %v), want (%q, nil)", got, err, Systemd)
		}
	})

	t.Run("detects openrc from PATH when systemd directory is absent or not a dir", func(t *testing.T) {
		got, err := detectLinux(
			func(path string) (os.FileInfo, error) {
				if path == "/run/systemd/system" {
					return fakeFileInfo{isDir: false}, nil
				}
				return nil, notFound
			},
			func(name string) (string, error) {
				if name == "rc-service" {
					return "/usr/bin/rc-service", nil
				}
				return "", notFound
			},
		)
		if err != nil || got != OpenRC {
			t.Fatalf("detectLinux() = (%q, %v), want (%q, nil)", got, err, OpenRC)
		}
	})

	t.Run("falls back to /sbin/rc-service for openrc", func(t *testing.T) {
		got, err := detectLinux(
			func(path string) (os.FileInfo, error) {
				if path == "/sbin/rc-service" {
					return fakeFileInfo{isDir: false}, nil
				}
				return nil, notFound
			},
			func(string) (string, error) { return "", notFound },
		)
		if err != nil || got != OpenRC {
			t.Fatalf("detectLinux() = (%q, %v), want (%q, nil)", got, err, OpenRC)
		}
	})

	t.Run("returns error when neither systemd nor openrc exists", func(t *testing.T) {
		_, err := detectLinux(
			func(string) (os.FileInfo, error) { return nil, notFound },
			func(string) (string, error) { return "", notFound },
		)
		if err == nil {
			t.Fatal("expected unsupported init system error")
		}
	})
}
