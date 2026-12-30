//go:build !linux || android

package tunguard

// Non-Linux desktop builds only observe release of the TUN.
func startRuleWatch() (ruleWatch, error) { return nil, nil }
