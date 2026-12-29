//go:build !windows && !darwin && (!linux || android)

package platform

import "errors"

func newRoutesBackend() (routesBackend, error) {
	return nil, errors.New("当前平台不支持系统路由配置")
}

// RoutesSupported reports whether the platform can manage system routes.
func RoutesSupported() bool { return false }
