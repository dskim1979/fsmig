package engine

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// ProbeResult is printed by "nexus-nas probe -json" and consumed by "nexus-nas remote"
// to check a host before any data is touched.
type ProbeResult struct {
	Version    string    `json:"version"`
	OS         string    `json:"os"`
	Arch       string    `json:"arch"`
	Host       string    `json:"host"`
	Privileged bool      `json:"privileged"`
	Src        PathCheck `json:"src"`
	Dst        PathCheck `json:"dst"`
	Notes      []string  `json:"notes,omitempty"`
}

type PathCheck struct {
	Path     string `json:"path"`
	OK       bool   `json:"ok"`
	Exists   bool   `json:"exists"`
	Writable bool   `json:"writable"`
	Error    string `json:"error,omitempty"`
}

func Probe(src, dst string, acl bool) *ProbeResult {
	host, _ := os.Hostname()
	r := &ProbeResult{Version: Version, OS: runtime.GOOS, Arch: runtime.GOARCH, Host: host}
	r.Notes = Preflight(&Options{Command: "copy", ACL: acl})
	r.Privileged = IsPrivileged()
	if src != "" {
		r.Src = checkSource(src)
	}
	if dst != "" {
		r.Dst = checkTarget(dst)
	}
	return r
}

func checkSource(p string) PathCheck {
	c := PathCheck{Path: p}
	fi, err := os.Stat(p)
	if err != nil {
		c.Error = err.Error()
		return c
	}
	c.Exists = true
	if !fi.IsDir() {
		c.Error = "not a directory"
		return c
	}
	f, err := os.Open(p)
	if err == nil {
		_, err = f.ReadDir(1)
		f.Close()
	}
	if err != nil && !errors.Is(err, io.EOF) {
		c.Error = "cannot list: " + err.Error()
		return c
	}
	c.OK = true
	return c
}

func checkTarget(p string) PathCheck {
	c := PathCheck{Path: p}
	dir := p
	fi, err := os.Stat(p)
	switch {
	case err == nil && !fi.IsDir():
		c.Exists = true
		c.Error = "exists and is not a directory"
		return c
	case err == nil:
		c.Exists = true
	case errors.Is(err, fs.ErrNotExist):
		dir = filepath.Dir(p) // will be created; its parent must be writable
		if _, err := os.Stat(dir); err != nil {
			c.Error = "parent directory: " + err.Error()
			return c
		}
	default:
		c.Error = err.Error()
		return c
	}
	f, err := os.CreateTemp(dir, tmpPrefix+"probe-")
	if err != nil {
		c.Error = "not writable: " + err.Error()
		return c
	}
	f.Close()
	os.Remove(f.Name())
	c.Writable, c.OK = true, true
	return c
}
