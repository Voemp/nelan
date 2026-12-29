// Command nelan is linked as a native library. The public ABI lives in
// include/nelan.h. No JNI, Objective-C or Go handles cross this boundary.
package main

/*
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
typedef int (*NelanProtect)(int);
static inline int invokeProtect(NelanProtect fn, int fd) { return fn(fd); }
*/
import "C"

import (
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
	"unsafe"

	"nelan/mobile/core"
)

const (
	maxRequest = core.MaxYAML*6 + 8192
	badRequest = `{"ok":false,"error":"移动内核请求格式无效","running":false}`
)

func main() {}

//export NelanCall
func NelanCall(request *C.char) *C.char {
	if request == nil {
		return C.CString(badRequest)
	}
	size := C.strnlen(request, maxRequest+1)
	if size == 0 || size > maxRequest {
		return C.CString(badRequest)
	}
	return C.CString(invoke(unsafe.Slice((*byte)(unsafe.Pointer(request)), int(size))))
}

func invoke(data []byte) (response string) {
	defer func() {
		// Never let a parser panic cross a C stack or expose raw input.
		if recover() != nil {
			response = `{"ok":false,"error":"移动内核操作失败"}`
		}
	}()
	if !utf8.Valid(data) {
		return badRequest
	}
	var req core.Request
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || req.Op == "" || dec.Decode(&struct{}{}) != io.EOF {
		return badRequest
	}
	out, err := json.Marshal(core.Call(req))
	if err != nil {
		return badRequest
	}
	return string(out)
}

//export NelanFree
func NelanFree(response *C.char) {
	C.free(unsafe.Pointer(response))
}

//export NelanSetProtect
func NelanSetProtect(fn C.NelanProtect) {
	if fn == nil {
		core.SetProtect(nil)
		return
	}
	core.SetProtect(func(fd int) bool { return C.invokeProtect(fn, C.int(fd)) == 1 })
}

//export NelanWritePacket
func NelanWritePacket(data *C.uint8_t, length C.int) C.int {
	if data == nil || length <= 0 || length > core.MTU {
		return -2
	}
	return C.int(core.WritePacket(unsafe.Slice((*byte)(unsafe.Pointer(data)), int(length))))
}

//export NelanReadPacket
func NelanReadPacket(data *C.uint8_t, capacity, timeoutMS C.int) C.int {
	if data == nil || capacity < core.MTU {
		return -2
	}
	return C.int(core.ReadPacket(unsafe.Slice((*byte)(unsafe.Pointer(data)), core.MTU), int(timeoutMS)))
}
