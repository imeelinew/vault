//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Foundation -framework LocalAuthentication
#include <stdlib.h>
char *vault_authenticate(const char *reason);
*/
import "C"

import (
	"errors"
	"unsafe"
)

func authenticate(reason string) error {
	request := C.CString(reason)
	defer C.free(unsafe.Pointer(request))
	message := C.vault_authenticate(request)
	if message == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(message))
	return errors.New(C.GoString(message))
}
