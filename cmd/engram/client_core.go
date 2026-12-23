//go:build engramclient && cgo

package main

/*
#include <stdint.h>
*/
import "C"

import (
	"strconv"
	"sync"
)

var clientMu sync.Mutex
var clientStop func()

//export EngramClientStart
func EngramClientStart(dir *C.char) C.int {
	clientMu.Lock()
	defer clientMu.Unlock()
	if clientStop != nil {
		return -1
	}
	port, stop, err := startClient(C.GoString(dir))
	if err != nil {
		newLogger().Error("client startup failed", "error", err)
		return -1
	}
	clientStop = stop
	newLogger().Info("client ready", "port", strconv.Itoa(port))
	return C.int(port)
}

//export EngramClientStop
func EngramClientStop() {
	clientMu.Lock()
	defer clientMu.Unlock()
	if clientStop != nil {
		clientStop()
		clientStop = nil
	}
}
