//go:build !windows && !linux

package main

import (
	"os/exec"
	"syscall"
)

func setPlatformSpecificAttrs(cmd *exec.Cmd, uid, gid int) {
	if uid < 0 || gid < 0 {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{
			Uid: uint32(uid),
			Gid: uint32(gid),
		},
	}
}
