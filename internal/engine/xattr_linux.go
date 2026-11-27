//go:build linux

package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

// On Linux, POSIX ACLs (system.posix_acl_access / _default) and NFSv4 ACLs
// (system.nfs4_acl) are exposed as extended attributes, so copying xattrs
// copies ACLs as well.
const xattrSupported = true

// Labels assigned by the target system; never copied or compared.
func ignoredXattr(name string) bool {
	return name == "security.selinux"
}

func listXattrs(path string) (map[string][]byte, error) {
	sz, err := unix.Llistxattr(path, nil)
	if err != nil {
		if errors.Is(err, unix.ENOTSUP) {
			return nil, nil
		}
		return nil, err
	}
	if sz == 0 {
		return nil, nil
	}
	buf := make([]byte, sz*2)
	sz, err = unix.Llistxattr(path, buf)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, name := range strings.Split(string(buf[:sz]), "\x00") {
		if name == "" || ignoredXattr(name) {
			continue
		}
		vsz, err := unix.Lgetxattr(path, name, nil)
		if err != nil {
			continue
		}
		v := make([]byte, vsz)
		if vsz > 0 {
			if vsz, err = unix.Lgetxattr(path, name, v); err != nil {
				continue
			}
		}
		out[name] = v[:vsz]
	}
	return out, nil
}

func copyXattrs(src, dst string, m *IDMap) []error {
	sx, err := listXattrs(src)
	if err != nil {
		return []error{fmt.Errorf("read xattrs: %w", err)}
	}
	remapACLs(sx, m)
	dx, err := listXattrs(dst)
	if err != nil {
		return []error{fmt.Errorf("read target xattrs: %w", err)}
	}
	var errs []error
	for name, v := range sx {
		if cur, ok := dx[name]; ok && bytes.Equal(cur, v) {
			continue
		}
		if err := unix.Lsetxattr(dst, name, v, 0); err != nil {
			errs = append(errs, fmt.Errorf("set xattr %s: %w", name, err))
		}
	}
	for name := range dx {
		if _, ok := sx[name]; !ok {
			unix.Lremovexattr(dst, name)
		}
	}
	return errs
}

// secFingerprint summarizes all xattrs (incl. ACLs) for comparison.
func secFingerprint(path string, m *IDMap) (string, error) {
	x, err := listXattrs(path)
	if err != nil {
		return "", err
	}
	remapACLs(x, m)
	names := make([]string, 0, len(x))
	for n := range x {
		names = append(names, n)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, n := range names {
		h.Write([]byte(n))
		h.Write([]byte{0})
		h.Write(x[n])
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// POSIX ACL xattr layout (linux/posix_acl_xattr.h, little-endian):
// u32 version, then entries of { u16 tag, u16 perm, u32 id }.
const (
	aclUser  = 0x02
	aclGroup = 0x08
)

// remapACLs rewrites the uids/gids stored inside POSIX ACL xattrs.
func remapACLs(x map[string][]byte, m *IDMap) {
	if m.Empty() {
		return
	}
	for _, name := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		v, ok := x[name]
		if !ok || len(v) < 4 || (len(v)-4)%8 != 0 {
			continue
		}
		out := append([]byte(nil), v...)
		for off := 4; off+8 <= len(out); off += 8 {
			tag := binary.LittleEndian.Uint16(out[off:])
			id := binary.LittleEndian.Uint32(out[off+4:])
			switch tag {
			case aclUser:
				binary.LittleEndian.PutUint32(out[off+4:], m.MapUID(id))
			case aclGroup:
				binary.LittleEndian.PutUint32(out[off+4:], m.MapGID(id))
			}
		}
		x[name] = out
	}
}
