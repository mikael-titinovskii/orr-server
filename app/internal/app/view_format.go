package app

import (
	"fmt"
	"time"
)

// timeWeightStopNames names the three stops the speed/price control offers, the
// order the ranking's exponent moves through.
var timeWeightStopNames = []string{"price", "balanced", "performance"}

// shortDuration renders a configured duration for a label. Hours and minutes are
// what the tuned windows use; sub-minute windows keep their seconds, and a
// sub-second one keeps its milliseconds rather than truncating to zero.
func shortDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	if d < time.Second {
		return d.String()
	}
	return fmt.Sprintf("%ds", int(d/time.Second))
}
