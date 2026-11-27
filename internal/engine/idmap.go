package engine

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// IDMap translates identities between the source and target environments.
//
// File format (one rule per line, '#' comments):
//
//	uid   1001  2001        # numeric Unix uid
//	gid   100   500
//	uid   *     65534       # any uid without a rule
//	gid   *     65534
//	user  alice bob         # Unix names, resolved on this host
//	group staff users
//	sid   S-1-5-21-111-222-333-1105  S-1-5-21-444-555-666-2201   # Windows
//	account OLDDOM\alice    NEWDOM\alice                          # resolved via the domain
//	fallback-owner NEWDOM\migration     # owner/group SIDs that don't resolve on
//	fallback-group NEWDOM\Domain Users  # this host are replaced by these
type IDMap struct {
	UID, GID      map[uint32]uint32
	UIDDefault    *uint32
	GIDDefault    *uint32
	SID           map[string]string // upper-case SID string -> SID string
	FallbackOwner string            // SID string
	FallbackGroup string
	Rules         int
	resolveMu     sync.Mutex
	resolveCache  map[string]bool
}

func (m *IDMap) Empty() bool { return m == nil || m.Rules == 0 }

func (m *IDMap) MapUID(u uint32) uint32 {
	if m == nil {
		return u
	}
	if v, ok := m.UID[u]; ok {
		return v
	}
	if m.UIDDefault != nil {
		return *m.UIDDefault
	}
	return u
}

func (m *IDMap) MapGID(g uint32) uint32 {
	if m == nil {
		return g
	}
	if v, ok := m.GID[g]; ok {
		return v
	}
	if m.GIDDefault != nil {
		return *m.GIDDefault
	}
	return g
}

func (m *IDMap) hasSIDRules() bool {
	return m != nil && (len(m.SID) > 0 || m.FallbackOwner != "" || m.FallbackGroup != "")
}

var sidRe = regexp.MustCompile(`S-1-[0-9]+(?:-[0-9]+)+`)

// MapSDDL rewrites every SID in an SDDL string using the SID rules, then
// applies the fallback owner/group when the resulting one does not resolve.
func (m *IDMap) MapSDDL(sddl string) string {
	if !m.hasSIDRules() {
		return sddl
	}
	if len(m.SID) > 0 {
		sddl = sidRe.ReplaceAllStringFunc(sddl, func(s string) string {
			if v, ok := m.SID[strings.ToUpper(s)]; ok {
				return v
			}
			return s
		})
	}
	if m.FallbackOwner != "" {
		sddl = replaceSDDLPart(sddl, "O:", m.FallbackOwner, m.resolvable)
	}
	if m.FallbackGroup != "" {
		sddl = replaceSDDLPart(sddl, "G:", m.FallbackGroup, m.resolvable)
	}
	return sddl
}

// replaceSDDLPart swaps the O: or G: component if it is a SID that does not
// resolve. Aliases like "BA" or "SY" are always kept.
func replaceSDDLPart(sddl, tag, fallback string, ok func(string) bool) string {
	i := strings.Index(sddl, tag)
	if i < 0 {
		return sddl
	}
	start := i + len(tag)
	end := len(sddl)
	for _, next := range []string{"O:", "G:", "D:", "S:"} {
		if next == tag {
			continue
		}
		if j := strings.Index(sddl[start:], next); j >= 0 && start+j < end {
			end = start + j
		}
	}
	val := sddl[start:end]
	if !strings.HasPrefix(val, "S-1-") || ok(val) {
		return sddl
	}
	return sddl[:start] + fallback + sddl[end:]
}

func (m *IDMap) resolvable(sid string) bool {
	m.resolveMu.Lock()
	defer m.resolveMu.Unlock()
	if m.resolveCache == nil {
		m.resolveCache = map[string]bool{}
	}
	if v, ok := m.resolveCache[sid]; ok {
		return v
	}
	v := sidResolvable(sid)
	m.resolveCache[sid] = v
	return v
}

func LoadIDMap(path string) (*IDMap, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	m := &IDMap{UID: map[uint32]uint32{}, GID: map[uint32]uint32{}, SID: map[string]string{}}
	sc := bufio.NewScanner(f)
	ln := 0
	for sc.Scan() {
		ln++
		line := sc.Text()
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		fields := splitRule(line)
		if len(fields) == 0 {
			continue
		}
		bad := func(err error) error { return fmt.Errorf("%s:%d: %v", path, ln, err) }
		kind := strings.ToLower(fields[0])
		if kind == "fallback-owner" || kind == "fallback-group" {
			if len(fields) != 2 {
				return nil, bad(fmt.Errorf("expected: %s ACCOUNT", kind))
			}
			sid, err := toSID(fields[1])
			if err != nil {
				return nil, bad(err)
			}
			if kind == "fallback-owner" {
				m.FallbackOwner = sid
			} else {
				m.FallbackGroup = sid
			}
			m.Rules++
			continue
		}
		if len(fields) != 3 {
			return nil, bad(fmt.Errorf("expected: KIND FROM TO"))
		}
		from, to := fields[1], fields[2]
		switch kind {
		case "uid", "gid", "user", "group":
			var a, b uint32
			var err error
			if b, err = lookupID(kind, to); err != nil {
				return nil, bad(err)
			}
			if from == "*" {
				if kind == "uid" || kind == "user" {
					m.UIDDefault = &b
				} else {
					m.GIDDefault = &b
				}
				break
			}
			if a, err = lookupID(kind, from); err != nil {
				return nil, bad(err)
			}
			if kind == "uid" || kind == "user" {
				m.UID[a] = b
			} else {
				m.GID[a] = b
			}
		case "sid", "account":
			a, err := toSID(from)
			if err != nil {
				return nil, bad(err)
			}
			b, err := toSID(to)
			if err != nil {
				return nil, bad(err)
			}
			m.SID[strings.ToUpper(a)] = b
		default:
			return nil, bad(fmt.Errorf("unknown rule %q", kind))
		}
		m.Rules++
	}
	return m, sc.Err()
}

// splitRule splits on whitespace but keeps "quoted names" together, since
// Windows group names often contain spaces ("Domain Users").
func splitRule(s string) []string {
	var out []string
	var cur strings.Builder
	inQ := false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case r == '"':
			inQ = !inQ
		case (r == ' ' || r == '\t') && !inQ:
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

func lookupID(kind, v string) (uint32, error) {
	if n, err := strconv.ParseUint(v, 10, 32); err == nil {
		return uint32(n), nil
	}
	if kind == "uid" || kind == "gid" {
		return 0, fmt.Errorf("%s must be numeric: %q", kind, v)
	}
	return lookupUnixName(kind, v)
}

func toSID(v string) (string, error) {
	if sidRe.MatchString(v) && sidRe.FindString(v) == v {
		return v, nil
	}
	return lookupAccountSID(v)
}
