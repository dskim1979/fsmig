package engine

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// caseCollisions returns, for children whose names differ only by case,
// every entry after the first one together with the name it collides with.
func caseCollisions(children []*Entry) map[*Entry]string {
	var out map[*Entry]string
	seen := make(map[string]string, len(children))
	for _, c := range children {
		name := filepath.Base(c.Rel)
		k := strings.ToUpper(strings.ToLower(name))
		if prev, ok := seen[k]; ok {
			if out == nil {
				out = map[*Entry]string{}
			}
			out[c] = prev
			continue
		}
		seen[k] = name
	}
	return out
}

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
// (NTFS, SMB shares, default APFS/HFS+).
func probeCaseInsensitive(dir string) bool {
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
