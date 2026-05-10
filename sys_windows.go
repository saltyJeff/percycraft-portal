//go:build windows

package main

import "os/exec"

func setPlatformSpecificAttrs(cmd *exec.Cmd, uid, gid int) {
	// PUID/PGID not supported on Windows
}
