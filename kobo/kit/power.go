package kit

// OnPower: a power_supply status that only a connected charger gives.
// "Not charging" is power present with the battery paused (warm, cold or
// topped up): still plugged in.
func OnPower(status string) bool {
	switch status {
	case "Charging", "Full", "Not charging":
		return true
	}
	return false
}
