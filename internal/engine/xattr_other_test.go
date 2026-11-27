//go:build !linux

package engine

func setXattrForTest(path, name, val string) error { return nil }
