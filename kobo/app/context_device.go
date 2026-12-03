//go:build linux && !sim

package main

import "github.com/reubenmade/kobo-pkm/kit"

func init() { appBuild = kit.Build }
