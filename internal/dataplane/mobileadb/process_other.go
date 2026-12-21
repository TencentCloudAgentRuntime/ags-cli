//go:build !unix

package mobileadb

import "os/exec"

// Keep CommandContext's direct process cancellation on non-Unix systems.
func configureCancellation(*exec.Cmd) {}
