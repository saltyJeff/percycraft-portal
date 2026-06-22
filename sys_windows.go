//go:build windows

package main

import "os/exec"

func setPlatformSpecificAttrs(cmd *exec.Cmd, uid, gid int) {
	// PUID/PGID not supported on Windows
}

func chownFile(path string, uid, gid int) {
	// Not supported on Windows
}

func getuid() int {
	return -1
}

func getgid() int {
	return -1
}
