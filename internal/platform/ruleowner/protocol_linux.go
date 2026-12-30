// Package ruleowner labels Linux policy entries installed by this process's
// bundled TUN. The byte is public, not proof of ownership. It supplements
// the in-memory session and complete rule and interface checks.
package ruleowner

import "math/rand/v2"

var protocol = uint8(200 + rand.IntN(40))

func Protocol() uint8 { return protocol }
