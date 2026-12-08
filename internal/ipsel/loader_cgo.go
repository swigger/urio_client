//go:build cgo && (darwin || linux || windows)

package ipsel

/*
#cgo linux LDFLAGS: -ldl
#define IPSEL_STATIC
#include "ipsel.h"
#include <stdlib.h>
#include <stdio.h>
#include <string.h>
#ifdef _WIN32
#include <windows.h>
#define SYMBOL(h, n) GetProcAddress((HMODULE)(h), (n))
#define UNLOAD(h) FreeLibrary((HMODULE)(h))
#else
#include <dlfcn.h>
#define SYMBOL(h, n) dlsym((h), (n))
#define UNLOAD(h) dlclose((h))
#endif

typedef struct {
    void *module;
    ipsel_handle_t *handle;
    int32_t (*create)(const char *, ipsel_handle_t **);
    void (*destroy)(ipsel_handle_t *);
    int32_t (*select_ip)(ipsel_handle_t *, const char *, ipsel_result_v1 *);
    int32_t (*select_best)(ipsel_handle_t *, const char *const *, size_t, size_t *, ipsel_result_v1 *);
    const char *(*last_error)(void);
} bridge;

static bridge *bridge_open(const char *path, const char *config, char *error, size_t size) {
    bridge *b = (bridge *)calloc(1, sizeof(bridge));
    if (!b) { snprintf(error, size, "out of memory"); return NULL; }
#ifdef _WIN32
    int len = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, path, -1, NULL, 0);
    wchar_t *wide = len > 0 ? (wchar_t *)calloc(len, sizeof(wchar_t)) : NULL;
    if (wide) {
        MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, path, -1, wide, len);
        b->module = (void *)LoadLibraryExW(wide, NULL, LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR | LOAD_LIBRARY_SEARCH_DEFAULT_DIRS);
        free(wide);
    }
#else
    b->module = dlopen(path, RTLD_NOW | RTLD_LOCAL);
#endif
    if (!b->module) {
        snprintf(error, size, "cannot load ipsel library (check path, architecture and dependencies)");
        free(b); return NULL;
    }
    b->create = (int32_t (*)(const char *, ipsel_handle_t **))SYMBOL(b->module, "ipsel_create");
    b->destroy = (void (*)(ipsel_handle_t *))SYMBOL(b->module, "ipsel_destroy");
    b->select_ip = (int32_t (*)(ipsel_handle_t *, const char *, ipsel_result_v1 *))SYMBOL(b->module, "ipsel_select");
    b->select_best = (int32_t (*)(ipsel_handle_t *, const char *const *, size_t, size_t *, ipsel_result_v1 *))SYMBOL(b->module, "ipsel_select_best");
    b->last_error = (const char *(*)(void))SYMBOL(b->module, "ipsel_last_error");
    if (!b->create || !b->destroy || !b->select_ip || !b->last_error) {
        snprintf(error, size, "ipsel library is missing required C ABI symbols");
        UNLOAD(b->module); free(b); return NULL;
    }
    if (!b->select_best) {
        snprintf(error, size, "ipsel library lacks ipsel_select_best; rebuild/update ip-sel for batch early-stop selection");
        UNLOAD(b->module); free(b); return NULL;
    }
    if (b->create(config, &b->handle) != 0) {
        // Read the thread-local error inside the same C call, before Go can
        // migrate this goroutine to a different OS thread.
        snprintf(error, size, "ipsel_create: %s", b->last_error());
        free(b); return NULL;
    }
    return b;
}
static int bridge_select(bridge *b, const char *ip, ipsel_result_v1 *out, char *error, size_t size) {
    int rc = b->select_ip(b->handle, ip, out);
    if (rc) snprintf(error, size, "ipsel_select: %s", b->last_error());
    return rc;
}
static int bridge_select_best(bridge *b, const char *const *ips, size_t count, size_t *index, ipsel_result_v1 *out, char *error, size_t size) {
    int rc = b->select_best(b->handle, ips, count, index, out);
    if (rc) snprintf(error, size, "ipsel_select_best: %s", b->last_error());
    return rc;
}
static void bridge_close(bridge *b) {
    b->destroy(b->handle);
    // Rust's TLS destructors can keep code references on Go worker threads.
    // Keep the module loaded for process lifetime; release the handle only.
    free(b);
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

type cBackend struct{ ptr *C.bridge }

func openBackend(path, config string) (backend, error) {
	p, cfg := C.CString(path), C.CString(config)
	defer C.free(unsafe.Pointer(p))
	defer C.free(unsafe.Pointer(cfg))
	var message [1024]C.char
	b := C.bridge_open(p, cfg, &message[0], C.size_t(len(message)))
	if b == nil {
		return nil, fmt.Errorf("%s: %s", path, C.GoString(&message[0]))
	}
	return &cBackend{ptr: b}, nil
}
func (b *cBackend) selectIP(ip string) (Result, error) {
	p := C.CString(ip)
	defer C.free(unsafe.Pointer(p))
	var out C.ipsel_result_v1
	var message [1024]C.char
	if C.bridge_select(b.ptr, p, &out, &message[0], C.size_t(len(message))) != 0 {
		return Result{}, fmt.Errorf("%s", C.GoString(&message[0]))
	}
	return Result{Category: uint32(out.category), Flags: uint32(out.flags), IP: C.GoString(&out.ip[0]), Reason: C.GoString(&out.reason[0])}, nil
}
func (b *cBackend) selectBest(ips []string) (Choice, error) {
	// Both the pointer array and its strings live in C memory.
	mem := C.calloc(C.size_t(len(ips)), C.size_t(unsafe.Sizeof((*C.char)(nil))))
	if mem == nil {
		return Choice{}, fmt.Errorf("allocate ipsel batch")
	}
	defer C.free(mem)
	pointers := unsafe.Slice((**C.char)(mem), len(ips))
	for i, ip := range ips {
		pointers[i] = C.CString(ip)
		defer C.free(unsafe.Pointer(pointers[i]))
	}
	var index C.size_t
	var out C.ipsel_result_v1
	var message [1024]C.char
	if C.bridge_select_best(b.ptr, (**C.char)(mem), C.size_t(len(ips)), &index, &out, &message[0], C.size_t(len(message))) != 0 {
		return Choice{}, fmt.Errorf("%s", C.GoString(&message[0]))
	}
	return Choice{Index: int(index), Result: Result{Category: uint32(out.category), Flags: uint32(out.flags), IP: C.GoString(&out.ip[0]), Reason: C.GoString(&out.reason[0])}}, nil
}
func (b *cBackend) close() { C.bridge_close(b.ptr) }
