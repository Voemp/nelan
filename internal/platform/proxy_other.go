//go:build !windows && !darwin && (!linux || android)

package platform

import "errors"

func newProxyBackend() (proxyBackend, error) {
	return nil, errors.New("当前平台不支持系统代理配置")
}

// ProxySupported reports whether the platform can configure the system proxy.
func ProxySupported() bool { return false }
