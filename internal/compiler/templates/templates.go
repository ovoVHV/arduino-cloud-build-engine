// Package templates owns the C++ input shared by offline and runtime linkers.
package templates

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
)

//go:embed OverlayEntrySrc.cpp.tmpl
var OverlayEntrySrc string

//go:embed CoreStubBody.cpp.tmpl
var CoreStubBody string

//go:embed WiFiStubBody.cpp.tmpl
var WiFiStubBody string

//go:embed BLEStubBody.cpp.tmpl
var BLEStubBody string

var Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(OverlayEntrySrc+CoreStubBody+WiFiStubBody+BLEStubBody)))
