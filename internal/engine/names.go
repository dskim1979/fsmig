package engine

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

var winReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// windowsNameProblem explains why name cannot be created on NTFS/SMB, or "".
func windowsNameProblem(name string) string {
	if !utf8.ValidString(name) {
		return "not valid UTF-8"
	}
	for _, r := range name {
		if r < 32 || strings.ContainsRune(`<>:"\|?*`, r) {
			return "contains a character not allowed on Windows"
		}
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return "ends with a dot or space"
	}
	base := strings.ToUpper(name)
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	if winReserved[strings.TrimRight(base, " ")] {
		return "reserved device name on Windows"
	}
	return ""
}

// probeCaseInsensitive reports whether dir treats names case-insensitively
// (NTFS, SMB shares, default APFS/HFS+). It first looks for an existing entry
// whose name contains letters and checks it under the other case, which only
// reads. Only if there is none and mayWrite is set does it create (and
// remove) a probe file.
func probeCaseInsensitive(dir string, mayWrite bool) bool {
	if v, ok := caseFromExisting(dir); ok {
		return v
	}
	if !mayWrite {
		return caseInsensitivePaths
	}
	f, err := os.CreateTemp(dir, tmpPrefix+"case-probe-")
	if err != nil {
		return caseInsensitivePaths
	}
	name := f.Name()
	f.Close()
	defer os.Remove(name)
	base := filepath.Base(name)
	_, err = os.Lstat(filepath.Join(dir, strings.ToUpper(base)))
	return err == nil
}

func caseFromExisting(dir string) (insensitive, ok bool) {
	d, err := os.Open(dir)
	if err != nil {
		return false, false
	}
	defer d.Close()
	names, _ := d.Readdirnames(256)
	for _, n := range names {
		other := swapCase(n)
		if other == n {
			continue
		}
		a, err1 := os.Lstat(filepath.Join(dir, n))
		if err1 != nil {
			continue
		}
		b, err2 := os.Lstat(filepath.Join(dir, other))
		if err2 != nil {
			return false, true // the other spelling does not exist
		}
		return os.SameFile(a, b), true // both exist: same entry only if insensitive
	}
	return false, false
}

func swapCase(s string) string {
	return strings.Map(func(r rune) rune {
		if u := unicode.ToUpper(r); u != r {
			return u
		}
		return unicode.ToLower(r)
	}, s)
}
