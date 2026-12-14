//go:build gui && guiintegration && cgo

package desktop

// #include "close_owner_darwin.h"
import "C"

func closeSheetOwner(view uintptr) {
	C.closeSheetOwner(C.uintptr_t(view))
}
