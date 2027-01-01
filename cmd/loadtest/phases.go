package main

import (
	"errors"
	"fmt"
	"strings"
)

func phaseRequest(phase, fqbn, code string, bypass bool) submitReq {
	if phase == "single" {
		return submitReq{FQBN: fqbn, Code: code, NoCache: bypass}
	}
	// All templates use this setup signature. Only the implementation changes
	// on the edit pass, leaving the sketch, header and library graph untouched.
	value := 17
	if phase == "cpp-edit" {
		value++
	}
	sketch := "#include \"probe.h\"\n" + strings.Replace(code, "void setup(){", "void setup(){delay(probeDelay());", 1)
	return submitReq{FQBN: fqbn, NoCache: bypass, Files: map[string]string{
		"sketch.ino": sketch,
		"probe.h":    "#pragma once\nunsigned long probeDelay();\n",
		"probe.cpp":  fmt.Sprintf("#include \"probe.h\"\nunsigned long probeDelay(){return %dUL;}\n", value),
	}}
}

func checkPhase(phase string, r *userResult, baseline []userResult) {
	if r.Err != nil {
		return
	}
	switch {
	case phase == "first" && r.CacheHit:
		r.Err = errors.New("first request hit an existing artifact; choose another seed")
	case phase == "artifact" && (!r.CacheHit || r.SHA256 != baseline[r.UserID].SHA256):
		r.Err = errors.New("identical request did not return the verified cached firmware")
	case phase == "cpp-edit" && r.SHA256 == baseline[r.UserID].SHA256:
		r.Err = errors.New("changed probe.cpp returned the initial firmware")
	case (phase == "recompile" || phase == "cpp-edit") && r.CacheHit:
		r.Err = errors.New("no_cache request reported a finished artifact hit")
	}
	if r.Err != nil {
		r.Stage = "phase-check"
	}
}
