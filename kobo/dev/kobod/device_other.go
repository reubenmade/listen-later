//go:build !linux

package main

import (
	"fmt"
	"os"
)

// Non-device builds exist only so the ssh/mdns paths can be exercised on the
// Mac before anything touches hardware.
func ensurePTS() {}

func shotCmd([]string) {
	fmt.Fprintln(os.Stderr, "kobod shot: framebuffer only exists on the device")
	os.Exit(1)
}

func keyheldCmd([]string) { os.Exit(1) }
