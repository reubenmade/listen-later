//go:build linux && !sim

package main

import (
	"os"
	"strings"

	"github.com/reubenmade/kobo-pkm/kit"
)

// loadBatteryLedger reads the kit's battery ledger: the rotated half first,
// then the live one.
func loadBatteryLedger() []battRow {
	var all []byte
	old := strings.TrimSuffix(kit.BatteryLogPath, ".log") + ".1.log"
	for _, p := range []string{old, kit.BatteryLogPath} {
		if b, err := os.ReadFile(p); err == nil {
			all = append(all, b...)
			all = append(all, '\n')
		}
	}
	return parseBattLedger(all)
}

func init() { activityHook = kit.SetActivity }
