package kit

import (
	"log"
	"os"
	"time"
	_ "time/tzdata" // the Kobo has no /usr/share/zoneinfo and no /etc/localtime
)

// defaultZone is the owner's. The system clock is true UTC (wifi.sh sets it
// by NTP with Nickel dead), and the stock image gives Go no local zone, so
// without this every clock on the device reads UTC. Override per app with
// `tz = Europe/London` in config.cfg; a TZ in the environment wins over both.
const defaultZone = "Pacific/Auckland"

func setLocalZone(cfg Config) {
	name := os.Getenv("TZ")
	if name == "" {
		name = cfg.Str("tz", defaultZone)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		log.Printf("tz: %q: %v — staying on UTC", name, err)
		return
	}
	time.Local = loc
	log.Printf("tz: %s", name)
}
