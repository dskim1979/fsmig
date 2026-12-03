package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/korean"
)

// NameConv converts file and directory names written in a legacy character
// set (EUC-KR/CP949 on old Korean NAS exports) to UTF-8 on the target. Names
// that are already valid UTF-8 are left as they are, because one share often
// holds both. The source is only read; only the names created on the target
// change.
type NameConv struct {
	Charset string
	enc     encoding.Encoding
}

// NewNameConv accepts cp949 (also euc-kr, uhc, ks_c_5601-1987). Go's
// korean.EUCKR decoder implements the CP949 superset, so names using the
// extended Hangul made on Windows (똠, 햏, …) convert too.
func NewNameConv(charset string) (*NameConv, error) {
	switch strings.ToLower(strings.ReplaceAll(charset, "_", "-")) {
	case "cp949", "euc-kr", "euckr", "uhc", "ms949", "ks-c-5601-1987", "windows-949":
		return &NameConv{Charset: "cp949", enc: korean.EUCKR}, nil
	}
	return nil, fmt.Errorf("-name-charset: unsupported character set %q (supported: cp949, euc-kr)", charset)
}

const maxNameBytes = 255 // NAME_MAX on NFS/most UNIX file systems

// Name returns the target spelling of one name. changed is false for names
// that are already UTF-8. ok is false when the name is neither UTF-8 nor
// valid in the legacy character set; it is then returned unchanged.
func (c *NameConv) Name(name string) (out string, changed, ok bool) {
	if c == nil || utf8.ValidString(name) {
		return name, false, true
	}
	b, err := c.enc.NewDecoder().Bytes([]byte(name))
	if err != nil || !utf8.Valid(b) || strings.ContainsRune(string(b), utf8.RuneError) ||
		strings.ContainsAny(string(b), "/\x00") {
		return name, false, false
	}
	return string(b), true, true
}

// Rel maps a source-relative path to the target-relative path.
func (c *NameConv) Rel(rel string) string {
	if c == nil || rel == "" || utf8.ValidString(rel) {
		return rel
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for i, p := range parts {
		parts[i], _, _ = c.Name(p)
	}
	return strings.Join(parts, string(filepath.Separator))
}

// Link maps a symlink target: its components are names like any other.
func (c *NameConv) Link(target string) string {
	if c == nil || utf8.ValidString(target) {
		return target
	}
	parts := strings.Split(target, "/")
	for i, p := range parts {
		parts[i], _, _ = c.Name(p)
	}
	return strings.Join(parts, "/")
}

// Legacy returns the legacy-charset spelling of a UTF-8 target name, used to
// find the source entry a target name came from. ok is false when the name
// has no such spelling (it can then only have come from a UTF-8 source name).
func (c *NameConv) Legacy(name string) (string, bool) {
	if c == nil || !utf8.ValidString(name) {
		return "", false
	}
	ascii := true
	for i := 0; i < len(name); i++ {
		if name[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return "", false
	}
	b, err := c.enc.NewEncoder().Bytes([]byte(name))
	if err != nil {
		return "", false
	}
	return string(b), true
}

// escapeName shows a name with its invalid bytes as \xNN, so names that are
// not UTF-8 can be printed and stored in JSON without loss.
func escapeName(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && n == 1 {
			fmt.Fprintf(&b, `\x%02X`, s[0])
		} else {
			b.WriteString(s[:n])
		}
		s = s[n:]
	}
	return b.String()
}

// srcHas reports whether the source directory has an entry that the target
// name came from: the same name, or its legacy-charset spelling.
func srcHas(dir, name string, c *NameConv) bool {
	if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
		return true
	}
	if l, ok := c.Legacy(name); ok {
		if _, err := os.Lstat(filepath.Join(dir, l)); err == nil {
			return true
		}
	}
	return false
}

// dstRel is the target-relative path for a source-relative one.
func (o *Options) dstRel(rel string) string { return o.nameConv.Rel(rel) }

// convState tracks, per directory, which source name produced each
// converted target name, to catch two source names that become one.
type convState struct {
	seen map[string]string // target name -> source name
}

// checkConv looks at one name under the conversion rules. It returns the
// target name and a problem description ("" when fine).
func (c *NameConv) check(name string, cs *convState) (target, problem string, changed bool) {
	t, changed, ok := c.Name(name)
	if !ok {
		return name, "not valid UTF-8 and not valid " + c.Charset, false
	}
	if len(t) > maxNameBytes {
		return t, fmt.Sprintf("name is %d bytes after conversion to UTF-8 (limit %d)", len(t), maxNameBytes), changed
	}
	if cs != nil {
		if prev, dup := cs.seen[t]; dup && prev != name {
			return t, "source name " + escapeName(name) + " becomes the same name as " + escapeName(prev) + " after conversion", changed
		}
		if len(cs.seen) < maxTrackedNames {
			cs.seen[t] = name
		}
	}
	return t, "", changed
}
