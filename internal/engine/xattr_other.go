//go:build unix && !linux

package engine

const xattrSupported = false

func copyXattrs(src, dst string, m *IDMap) []error         { return nil }
func secFingerprint(path string, m *IDMap) (string, error) { return "", nil }
