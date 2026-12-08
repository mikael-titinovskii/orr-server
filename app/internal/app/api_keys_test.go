package app

import "testing"

// TestValidKeyColor keeps the stored palette to the names the dashboard can
// render, so a stray value cannot reach the browser.
func TestValidKeyColor(t *testing.T) {
	for _, color := range []string{"blue", "teal", "green", "amber", "red", "pink", "purple", "gray"} {
		if !validKeyColor(color) {
			t.Fatalf("%q was refused", color)
		}
	}
	for _, color := range []string{"", "orange", "BLUE", "#5b9dff", "purple "} {
		if validKeyColor(color) {
			t.Fatalf("%q was accepted", color)
		}
	}
}
