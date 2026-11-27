//go:build windows

package engine

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	hardlinksSupported   = false
	sparseSupported      = false
	caseInsensitivePaths = true
)

// Privileges enabled by Preflight. With SeBackupPrivilege/SeRestorePrivilege
// (Administrators, Backup Operators) files are opened with backup semantics,
// bypassing their ACLs, and any owner SID can be written.
var privBackup, privRestore, privSecurity bool

func sysFromInfo(fi fs.FileInfo) Sys {
	s := Sys{Blocks: -1}
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		s.WinAttrs = d.FileAttributes
		s.BTime = time.Unix(0, d.CreationTime.Nanoseconds())
		s.ATime = time.Unix(0, d.LastAccessTime.Nanoseconds())
	}
	return s
}

// longPath converts to the \\?\ form so paths beyond MAX_PATH work with the
// raw Win32 calls used below.
func longPath(p string) string {
	if strings.HasPrefix(p, `\\?\`) {
		return p
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if strings.HasPrefix(abs, `\\`) {
		return `\\?\UNC\` + abs[2:]
	}
	return `\\?\` + abs
}

func openHandle(path string, access uint32, disposition uint32, flags uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(longPath(path))
	if err != nil {
		return windows.InvalidHandle, err
	}
	h, err := windows.CreateFile(p, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, disposition, flags|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return windows.InvalidHandle, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return h, nil
}

func openSrc(path string) (*os.File, error) {
	h, err := openHandle(path, windows.GENERIC_READ, windows.OPEN_EXISTING, windows.FILE_FLAG_SEQUENTIAL_SCAN)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func createDst(path string) (*os.File, error) {
	h, err := openHandle(path, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.CREATE_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func makeWritable(path string) {
	p, err := windows.UTF16PtrFromString(longPath(path))
	if err != nil {
		return
	}
	if a, err := windows.GetFileAttributes(p); err == nil && a&windows.FILE_ATTRIBUTE_READONLY != 0 {
		windows.SetFileAttributes(p, a&^windows.FILE_ATTRIBUTE_READONLY)
	}
}

func ensureDirWritable(path string, fi fs.FileInfo) {}

func restoreAtime(e *Entry) {
	if e.Sys.ATime.IsZero() {
		return
	}
	h, err := openHandle(e.Path, windows.FILE_WRITE_ATTRIBUTES, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	at := windows.NsecToFiletime(e.Sys.ATime.UnixNano())
	windows.SetFileTime(h, nil, &at, nil)
}

const settableAttrs = windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_HIDDEN |
	windows.FILE_ATTRIBUTE_SYSTEM | windows.FILE_ATTRIBUTE_ARCHIVE |
	windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED | windows.FILE_ATTRIBUTE_OFFLINE

func applyMeta(e *Entry, dst string, opt *Options) []error {
	var errs []error
	if opt.ACL {
		if err := copySecurity(e.Path, dst, opt.IDMap); err != nil {
			errs = append(errs, err)
		}
	}
	if err := setTimes(dst, e); err != nil {
		errs = append(errs, fmt.Errorf("set times: %w", err))
	}
	if !opt.NoPerm && e.Kind != KindSymlink {
		a := e.Sys.WinAttrs & settableAttrs
		if a == 0 {
			a = windows.FILE_ATTRIBUTE_NORMAL
		}
		p, _ := windows.UTF16PtrFromString(longPath(dst))
		if err := windows.SetFileAttributes(p, a); err != nil {
			errs = append(errs, fmt.Errorf("set attributes: %w", err))
		}
	}
	return errs
}

func setTimes(dst string, e *Entry) error {
	h, err := openHandle(dst, windows.FILE_WRITE_ATTRIBUTES, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	mt := windows.NsecToFiletime(e.MTime.UnixNano())
	at := windows.NsecToFiletime(e.atime().UnixNano())
	var ct *windows.Filetime
	if !e.Sys.BTime.IsZero() {
		c := windows.NsecToFiletime(e.Sys.BTime.UnixNano())
		ct = &c
	}
	return windows.SetFileTime(h, ct, &at, &mt)
}

func metaDiff(e *Entry, dst string, dfi fs.FileInfo, opt *Options) []string {
	var d []string
	if !opt.NoPerm && e.Kind != KindSymlink {
		if sysFromInfo(dfi).WinAttrs&settableAttrs != e.Sys.WinAttrs&settableAttrs {
			d = append(d, "attrs")
		}
	}
	if opt.ACL {
		a, err1 := secFingerprint(e.Path, opt.IDMap)
		b, err2 := secFingerprint(dst, nil)
		if err1 == nil && err2 == nil && a != b {
			d = append(d, "acl")
		}
	}
	if opt.ADS && e.Kind == KindFile {
		a, err1 := streamFingerprint(e.Path)
		b, err2 := streamFingerprint(dst)
		if err1 == nil && err2 == nil && a != b {
			d = append(d, "ads")
		}
	}
	return d
}

// ---- security descriptors ----

func secInfo() windows.SECURITY_INFORMATION {
	info := windows.SECURITY_INFORMATION(windows.OWNER_SECURITY_INFORMATION |
		windows.GROUP_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION)
	if privSecurity {
		info |= windows.SACL_SECURITY_INFORMATION
	}
	return info
}

func readSD(path string) (*windows.SECURITY_DESCRIPTOR, error) {
	access := uint32(windows.READ_CONTROL)
	if privSecurity {
		access |= windows.ACCESS_SYSTEM_SECURITY
	}
	h, err := openHandle(path, access, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	return windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, secInfo())
}

// copySecurity writes the source security descriptor verbatim (owner, group,
// DACL incl. inheritance flags, SACL when permitted). SetKernelObjectSecurity
// is used instead of SetNamedSecurityInfo so that no inheritance is
// recomputed or propagated to children — the copy is exact and O(1).
func copySecurity(src, dst string, m *IDMap) error {
	sd, err := readSD(src)
	if err != nil {
		return fmt.Errorf("read security: %w", err)
	}
	if m.hasSIDRules() {
		// Translate SIDs (domain migration) via SDDL and rebuild the descriptor.
		if sd, err = windows.SecurityDescriptorFromString(m.MapSDDL(sd.String())); err != nil {
			return fmt.Errorf("map SIDs: %w", err)
		}
	}
	info := secInfo()
	access := uint32(windows.WRITE_DAC | windows.WRITE_OWNER)
	if privSecurity {
		access |= windows.ACCESS_SYSTEM_SECURITY
	}
	h, err := openHandle(dst, access, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		return fmt.Errorf("write security: %w", err)
	}
	defer windows.CloseHandle(h)
	if err := windows.SetKernelObjectSecurity(h, info, sd); err != nil {
		// Without SeRestorePrivilege an arbitrary owner cannot be set:
		// keep the DACL and report the owner problem.
		if err2 := windows.SetKernelObjectSecurity(h, info&^windows.OWNER_SECURITY_INFORMATION, sd); err2 == nil {
			return fmt.Errorf("owner not preserved (need SeRestorePrivilege): %w", err)
		}
		return fmt.Errorf("write security: %w", err)
	}
	return nil
}

func secFingerprint(path string, m *IDMap) (string, error) {
	sd, err := readSD(path)
	if err != nil {
		return "", err
	}
	if m.hasSIDRules() {
		// normalize through the same SDDL round trip used when writing
		if sd, err = windows.SecurityDescriptorFromString(m.MapSDDL(sd.String())); err != nil {
			return "", err
		}
	}
	return sd.String(), nil
}

func lookupUnixName(kind, name string) (uint32, error) {
	return 0, fmt.Errorf("%s names can only be resolved on Unix; use the numeric id", kind)
}

func lookupAccountSID(name string) (string, error) {
	sid, _, _, err := windows.LookupSID("", name)
	if err != nil {
		return "", fmt.Errorf("resolve account %q: %w", name, err)
	}
	return sid.String(), nil
}

func sidResolvable(s string) bool {
	sid, err := windows.StringToSid(s)
	if err != nil {
		return false
	}
	_, _, _, err = sid.LookupAccount("")
	return err == nil
}

// ---- alternate data streams ----

var (
	modkernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procFindFirstStreamW = modkernel32.NewProc("FindFirstStreamW")
	procFindNextStreamW  = modkernel32.NewProc("FindNextStreamW")
	modadvapi32          = windows.NewLazySystemDLL("advapi32.dll")
	procAdjustTokenPriv  = modadvapi32.NewProc("AdjustTokenPrivileges")
)

type win32FindStreamData struct {
	StreamSize int64
	StreamName [windows.MAX_PATH + 36]uint16
}

type stream struct {
	name string // ":name:$DATA"
	size int64
}

func listStreams(path string) ([]stream, error) {
	p, err := windows.UTF16PtrFromString(longPath(path))
	if err != nil {
		return nil, err
	}
	var d win32FindStreamData
	h, _, e := procFindFirstStreamW.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&d)), 0)
	if windows.Handle(h) == windows.InvalidHandle {
		if e == windows.ERROR_HANDLE_EOF {
			return nil, nil
		}
		return nil, e
	}
	defer windows.FindClose(windows.Handle(h))
	var out []stream
	for {
		name := windows.UTF16ToString(d.StreamName[:])
		if name != "::$DATA" {
			out = append(out, stream{name, d.StreamSize})
		}
		r, _, e := procFindNextStreamW.Call(h, uintptr(unsafe.Pointer(&d)))
		if r == 0 {
			if e == windows.ERROR_HANDLE_EOF {
				return out, nil
			}
			return out, e
		}
	}
}

func copyStreams(src, dst string) error {
	streams, err := listStreams(src)
	if err != nil {
		return err
	}
	for _, s := range streams {
		if err := copyOneStream(src+s.name, dst+s.name); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	return nil
}

func copyOneStream(src, dst string) error {
	in, err := openSrc(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := createDst(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func streamFingerprint(path string) (string, error) {
	s, err := listStreams(path)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, x := range s {
		fmt.Fprintf(&b, "%s=%d;", x.name, x.size)
	}
	return b.String(), nil
}

// ---- privileges ----

func enablePrivilege(name string) bool {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(),
		windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		return false
	}
	defer tok.Close()
	var luid windows.LUID
	n, _ := windows.UTF16PtrFromString(name)
	if err := windows.LookupPrivilegeValue(nil, n, &luid); err != nil {
		return false
	}
	tp := windows.Tokenprivileges{PrivilegeCount: 1}
	tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	// Called directly: success with ERROR_NOT_ALL_ASSIGNED means "not held".
	r, _, e := procAdjustTokenPriv.Call(uintptr(tok), 0, uintptr(unsafe.Pointer(&tp)), 0, 0, 0)
	return r != 0 && e != windows.ERROR_NOT_ALL_ASSIGNED
}

func IsPrivileged() bool { return enablePrivilege("SeBackupPrivilege") }

func Preflight(opt *Options) []string {
	privBackup = enablePrivilege("SeBackupPrivilege")
	privRestore = enablePrivilege("SeRestorePrivilege")
	privSecurity = enablePrivilege("SeSecurityPrivilege")
	enablePrivilege("SeTakeOwnershipPrivilege")
	var notes []string
	notes = append(notes, fmt.Sprintf("privileges: SeBackup=%v SeRestore=%v SeSecurity=%v", privBackup, privRestore, privSecurity))
	if !privBackup {
		notes = append(notes, "SeBackupPrivilege not held: files you cannot read will fail (run as Administrator or Backup Operators)")
	}
	if opt.ACL && !privRestore && opt.Command != "verify" && opt.Command != "scan" {
		notes = append(notes, "SeRestorePrivilege not held: file owners will not be preserved")
	}
	if opt.ACL && !privSecurity {
		notes = append(notes, "SeSecurityPrivilege not held: audit ACLs (SACL) are not copied")
	}
	return notes
}

func uidName(uid uint32) string { return fmt.Sprint(uid) }
