//go:build android || ios

package desktop

import "nelan/internal/mobile"

// Run keeps the single main package usable by both MyGo mobile hosts.
func Run() { mobile.Run() }
