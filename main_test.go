package main

import "testing"

func TestInvokedAs(t *testing.T) {
	for arg, want := range map[string]string{
		"nexus-nas": "nexus-nas", "./nexus-nas-1.4.0-linux-amd64": "nexus-nas", "/tmp/nn": "nexus-nas",
		"/opt/fsmig/nexus-nas": "nexus-nas", "/usr/local/bin/fsmig": "fsmig", `C:\tools\FSMIG.EXE`: "fsmig",
	} {
		if got := invokedAs(arg); got != want {
			t.Errorf("invokedAs(%q) = %q, want %q", arg, got, want)
		}
	}
}
