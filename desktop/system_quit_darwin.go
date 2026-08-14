//go:build darwin

package main

/*
#cgo darwin LDFLAGS: -framework Cocoa
void installRexSystemQuitHook(void);
*/
import "C"

import "sync"

var installSystemQuitHookOnce sync.Once

func installSystemQuitHook() {
	installSystemQuitHookOnce.Do(func() {
		C.installRexSystemQuitHook()
	})
}

//export RexMarkSystemQuit
func RexMarkSystemQuit() {
	markSystemQuitRequested()
}
