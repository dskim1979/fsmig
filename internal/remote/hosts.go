// Package remote runs one nexus-nas command on many hosts over SSH: it deploys
// the matching binary, checks every host, runs all plan nodes at once,
// streams their output, retries failures and merges the reports.
package remote

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// Host is one line of the hosts file; line order is the plan node number.
//
//	# ssh-target           optional per-host settings
//	migrator@nfs-a         src=/mnt/old dst=/mnt/new
//	migrator@nfs-b
//	admin@winfs01          src=\\old\share dst=\\new\share
//	root@aix01             bin=/usr/local/bin/nexus-nas
//
// Keys: src, dst (paths differ per host), os, arch (skip detection),
// bin (nexus-nas already installed there; no upload).
type Host struct {
	Target        string
	Src, Dst      string
	OS, Arch, Bin string
}

func (h Host) String() string { return h.Target }

// ParseHosts reads a hosts file, or a comma-separated list of ssh targets.
func ParseHosts(spec string) ([]Host, error) {
	if _, err := os.Stat(spec); err != nil {
		if strings.ContainsAny(spec, "/\\") && !strings.Contains(spec, ",") {
			return nil, err
		}
		var out []Host
		for _, t := range strings.Split(spec, ",") {
			if t = strings.TrimSpace(t); t != "" {
				out = append(out, Host{Target: t})
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("no hosts in %q", spec)
		}
		return out, nil
	}
	f, err := os.Open(spec)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Host
	sc := bufio.NewScanner(f)
	ln := 0
	for sc.Scan() {
		ln++
		line := sc.Text()
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		h := Host{Target: fields[0]}
		for _, kv := range fields[1:] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || v == "" {
				return nil, fmt.Errorf("%s:%d: expected key=value, got %q", spec, ln, kv)
			}
			switch strings.ToLower(k) {
			case "src":
				h.Src = v
			case "dst":
				h.Dst = v
			case "os":
				h.OS = strings.ToLower(v)
			case "arch":
				h.Arch = strings.ToLower(v)
			case "bin":
				h.Bin = v
			default:
				return nil, fmt.Errorf("%s:%d: unknown key %q (src, dst, os, arch, bin)", spec, ln, k)
			}
		}
		out = append(out, h)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no hosts", spec)
	}
	return out, nil
}
