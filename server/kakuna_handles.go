package server

import (
	_ "embed"
	"strings"
)

// A handle on the PDS's own domains cannot use a reserved name, as in the reference PDS, which answers
// HandleNotAvailable. The list is the reference's own (packages/pds/src/handle/reserved.ts): atproto terms, names
// such as admin and support, and well-known accounts. It applies to createAccount and a user's own updateHandle, and
// not to an admin's updateAccountHandle, as in the reference.

//go:embed kakuna_reserved_handles.txt
var kakunaReservedHandlesFile string

var kakunaReservedHandles = func() map[string]struct{} {
	names := map[string]struct{}{}
	for _, name := range strings.Fields(kakunaReservedHandlesFile) {
		names[name] = struct{}{}
	}
	return names
}()

// kakunaReservedHandle reports whether name, the part of a handle before the PDS's handle domain, is reserved.
func kakunaReservedHandle(name string) bool {
	_, reserved := kakunaReservedHandles[name]
	return reserved
}
