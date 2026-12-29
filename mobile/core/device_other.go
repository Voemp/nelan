//go:build !android

package core

import (
	"errors"
	"io"
)

func borrowTUN(int) (io.ReadWriteCloser, error) {
	return nil, errors.New("此平台不能使用 Android TUN 描述符")
}
