//go:build !linux

package main

import "github.com/gliderlabs/ssh"

func usbRescueLoop(*ssh.Server) {}
