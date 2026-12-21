package main

import "testing"

func TestInvokedAs(t *testing.T) {
	for arg, want := range map[string]string{
		"nxnas": "nxnas", "./nxnas-1.4.0-linux-amd64": "nxnas", "/tmp/nn": "nxnas",
		"/opt/fsmig/nxnas": "nxnas", "/usr/local/bin/fsmig": "fsmig", `C:\tools\FSMIG.EXE`: "fsmig",
	} {
		if got := invokedAs(arg); got != want {
			t.Errorf("invokedAs(%q) = %q, want %q", arg, got, want)
		}
	}
}
