//go:build (!windows && !linux && !darwin) || ios || android

package tunguard

import (
	"context"
	"errors"
)

func platformState(context.Context, *Snapshot) error { return errors.ErrUnsupported }
