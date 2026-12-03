package engine

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path"
	"sort"
	"strings"
)

// A Plan splits one migration across several hosts ("nodes"). Every unit is
// a subtree at Depth levels below the source root; units are balanced by
// estimated cost (bytes plus a per-file overhead). Each node runs the same
// command with -plan FILE -node K and only touches its own units. Entries
// shallower than Depth (and their directory metadata) belong to node 0.
type Plan struct {
	Tool    string         `json:"tool"`
	Source  string         `json:"source"`
	Depth   int            `json:"depth"`
	Nodes   int            `json:"nodes"`
	Units   map[string]int `json:"units"` // slash path -> node
	Load    []NodeLoad     `json:"load"`
	Created string         `json:"created"`
}

type NodeLoad struct {
	Node  int   `json:"node"`
	Units int   `json:"units"`
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

// perFileCost approximates per-file overhead (open/create/setattr round trips)
// as an equivalent number of bytes, so a tree of many tiny files is not
// underestimated.
const perFileCost = 256 << 10

type unitStat struct {
	name         string
	files, bytes int64
}

func BuildPlan(src string, depth, nodes int, units map[string]*NamedStat, created string) *Plan {
	list := make([]unitStat, 0, len(units))
	for k, v := range units {
		list = append(list, unitStat{k, v.Files, v.Bytes})
	}
	cost := func(u unitStat) int64 { return u.bytes + u.files*perFileCost }
	sort.Slice(list, func(i, j int) bool {
		if cost(list[i]) != cost(list[j]) {
			return cost(list[i]) > cost(list[j])
		}
		return list[i].name < list[j].name
	})
	p := &Plan{Tool: "fsmig", Source: src, Depth: depth, Nodes: nodes, Units: map[string]int{}, Created: created}
	load := make([]int64, nodes)
	p.Load = make([]NodeLoad, nodes)
	for i := range p.Load {
		p.Load[i].Node = i
	}
	// Longest-processing-time-first: biggest unit to the least-loaded node.
	for _, u := range list {
		best := 0
		for n := 1; n < nodes; n++ {
			if load[n] < load[best] {
				best = n
			}
		}
		load[best] += cost(u)
		p.Units[escapeName(u.name)] = best // JSON cannot hold non-UTF-8 names
		p.Load[best].Units++
		p.Load[best].Files += u.files
		p.Load[best].Bytes += u.bytes
	}
	return p
}

func (p *Plan) Write(file string) error {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, append(b, '\n'), 0o644)
}

func LoadPlan(file string) (*Plan, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	p := &Plan{}
	if err := json.Unmarshal(b, p); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if p.Depth < 1 || p.Nodes < 1 {
		return nil, fmt.Errorf("%s: invalid plan (depth %d, nodes %d)", file, p.Depth, p.Nodes)
	}
	return p, nil
}

// Partition is a plan seen from one node.
type Partition struct {
	plan *Plan
	node int
}

func NewPartition(p *Plan, node int) (*Partition, error) {
	if node < 0 || node >= p.Nodes {
		return nil, fmt.Errorf("-node must be between 0 and %d", p.Nodes-1)
	}
	return &Partition{plan: p, node: node}, nil
}

// Includes reports whether this node handles rel. Directories above the
// unit depth are always traversed (they are shared ancestors).
func (pt *Partition) Includes(rel string, isDir bool) bool {
	if pt == nil {
		return true
	}
	d := depth(rel)
	switch {
	case d < pt.plan.Depth:
		return isDir || pt.node == 0
	case d == pt.plan.Depth:
		return pt.owner(relSlash(rel)) == pt.node
	default:
		return true
	}
}

// OwnsShared reports whether this node manages shared ancestor directories
// (their metadata and extra-entry deletion/reporting).
func (pt *Partition) OwnsShared(rel string) bool {
	return pt == nil || depth(rel) >= pt.plan.Depth || pt.node == 0
}

func (pt *Partition) owner(unit string) int {
	if n, ok := pt.plan.Units[escapeName(unit)]; ok {
		return n
	}
	// Created after the plan was made: deterministic hash.
	h := fnv.New32a()
	h.Write([]byte(unit))
	return int(h.Sum32() % uint32(pt.plan.Nodes))
}

// unitKey returns the first depth components of rel ("" if rel is shallower).
func unitKey(rel string, d int) string {
	s := relSlash(rel)
	parts := strings.SplitN(s, "/", d+1)
	if len(parts) < d {
		return ""
	}
	return path.Join(parts[:d]...)
}
