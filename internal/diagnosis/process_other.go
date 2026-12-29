//go:build !windows && (!linux || android) && (!darwin || ios)

package diagnosis

import "context"

func processIDs(context.Context) ([]int32, error) {
	return nil, ErrUnavailable
}

func application(context.Context, int32) (Application, error) {
	return Application{}, ErrUnavailable
}
