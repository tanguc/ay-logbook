package main

/*
#include <stdint.h>
#include <stdlib.h>

typedef struct { void* ptr; size_t len; } tosun_buffer;
typedef struct { uint32_t abi_version; void* host_ctx; void* call; void* free_buffer; } tosun_host_api;
typedef int (*tosun_plugin_call_fn)(char*, uint8_t*, size_t, tosun_buffer*);
typedef void (*tosun_plugin_free_fn)(void*, size_t);
typedef void (*tosun_plugin_shutdown_fn)(void);
typedef struct {
 uint32_t abi_version;
 tosun_plugin_call_fn call;
 tosun_plugin_free_fn free_buffer;
 tosun_plugin_shutdown_fn shutdown;
} tosun_plugin_api;
extern int tosunPluginCall(char*, uint8_t*, size_t, tosun_buffer*);
extern void tosunPluginFree(void*, size_t);
extern void tosunPluginShutdown(void);
*/
import "C"

import (
	"unsafe"

	"github.com/tanguc/tosun-gateway/v8/sdk/pluginabi"
)

// cgo's C.GoBytes accepts a signed C int; reject overflow, not client context sizes
const maxRPCBytes = (1 << 31) - 1

func main() {}

//export tosun_plugin_init
func tosun_plugin_init(host *C.tosun_host_api, plugin *C.tosun_plugin_api) C.int {
	if host == nil || host.abi_version != C.uint32_t(pluginabi.ABIVersion) || plugin == nil {
		return 1
	}
	plugin.abi_version = C.uint32_t(pluginabi.ABIVersion)
	plugin.call = C.tosun_plugin_call_fn(C.tosunPluginCall)
	plugin.free_buffer = C.tosun_plugin_free_fn(C.tosunPluginFree)
	plugin.shutdown = C.tosun_plugin_shutdown_fn(C.tosunPluginShutdown)
	return 0
}

//export tosunPluginCall
func tosunPluginCall(method *C.char, request *C.uint8_t, size C.size_t, response *C.tosun_buffer) (result C.int) {
	if response == nil {
		return 1
	}
	response.ptr = nil
	response.len = 0
	defer func() {
		if recover() != nil {
			if response.ptr != nil {
				C.free(response.ptr)
				response.ptr = nil
				response.len = 0
			}
			runtimePlugin.markPanic()
			writeResponse(response, failure(errPanic))
			result = 1
		}
	}()
	if method == nil || size > maxRPCBytes || (size > 0 && request == nil) {
		writeResponse(response, failure())
		return 1
	}
	var data []byte
	if size > 0 {
		data = C.GoBytes(unsafe.Pointer(request), C.int(size))
	}
	raw, err := runtimePlugin.handle(C.GoString(method), data)
	if err != nil {
		writeResponse(response, failure(err))
		return 1
	}
	if !writeResponse(response, raw) {
		return 1
	}
	return 0
}

//export tosunPluginFree
func tosunPluginFree(ptr unsafe.Pointer, _ C.size_t) {
	if ptr != nil {
		C.free(ptr)
	}
}

//export tosunPluginShutdown
func tosunPluginShutdown() {
	defer func() {
		if recover() != nil {
			runtimePlugin.markPanic()
		}
	}()
	_ = runtimePlugin.shutdown()
}

func writeResponse(response *C.tosun_buffer, raw []byte) bool {
	if response == nil || len(raw) == 0 {
		return false
	}
	ptr := C.CBytes(raw)
	if ptr == nil {
		return false
	}
	response.ptr = ptr
	response.len = C.size_t(len(raw))
	return true
}
