//go:build linux

package main

import (
	"log/slog"
	"os"
	"os/exec"
	"syscall"
)

func setPlatformSpecificAttrs(cmd *exec.Cmd, uid, gid int) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Pdeathsig: syscall.SIGKILL,
	}
	if uid >= 0 && gid >= 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{
			Uid: uint32(uid),
			Gid: uint32(gid),
		}
	}
}

func chownFile(path string, uid, gid int) {
	if uid < 0 || gid < 0 {
		return
	}
	if err := os.Chown(path, uid, gid); err != nil {
		slog.Error("Failed to chown file", "path", path, "uid", uid, "gid", gid, "error", err)
	}
}

func getuid() int {
	return os.Getuid()
}

func getgid() int {
	return os.Getgid()
}
