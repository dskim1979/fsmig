package engine

import (
	"path"
	"strings"
)

// Filter excludes entries by glob pattern.
//
//	"*.tmp"       matches the base name anywhere in the tree
//	"logs/2020/*" matches the relative path from the root
//	"cache/"      trailing slash: directories only
type Filter struct {
	pats []pattern
}

type pattern struct {
	glob    string
	dirOnly bool
	hasPath bool
}

func NewFilter(globs []string) (*Filter, error) {
	f := &Filter{}
	for _, g := range globs {
		g = strings.TrimSpace(g)
		if g == "" {
			continue
		}
		p := pattern{}
		if strings.HasSuffix(g, "/") {
			p.dirOnly = true
			g = strings.TrimSuffix(g, "/")
		}
		g = strings.TrimPrefix(g, "/")
		p.hasPath = strings.Contains(g, "/")
		if _, err := path.Match(g, ""); err != nil {
			return nil, err
		}
		p.glob = g
		f.pats = append(f.pats, p)
	}
	return f, nil
}

// Excluded reports whether rel (OS separators) should be skipped.
func (f *Filter) Excluded(rel string, isDir bool) bool {
	if f == nil || rel == "" {
		return false
	}
	s := relSlash(rel)
	if strings.HasPrefix(path.Base(s), tmpPrefix) {
		return true
	}
	for _, p := range f.pats {
		if p.dirOnly && !isDir {
			continue
		}
		target := path.Base(s)
		if p.hasPath {
			target = s
		}
		if ok, _ := path.Match(p.glob, target); ok {
			return true
		}
	}
	return false
}
