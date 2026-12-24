//go:build !windows

package auth

import "os/exec"

func hideConsoleWindow(*exec.Cmd) {}
