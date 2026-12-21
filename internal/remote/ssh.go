package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
)

// SSH wraps the system ssh/scp clients so the user's ssh config, keys,
// agent, jump hosts and known_hosts checking all apply unchanged.
type SSH struct {
	SSHCmd string   // default "ssh"
	SCPCmd string   // default "scp"
	Opts   []string // extra options for both, e.g. -o Port=2222 -i key
}

// exit code ssh uses for its own (connection/auth) failures
const sshFailure = 255

// base puts the user's options first: ssh uses the first value it sees for
// each option, so -ssh-opt "-o ConnectTimeout=3" overrides the defaults.
func (s *SSH) base() []string {
	out := append([]string(nil), s.Opts...)
	return append(out, "-o", "BatchMode=yes", "-o", "ConnectTimeout=15",
		"-o", "ServerAliveInterval=30", "-o", "ServerAliveCountMax=4")
}

// Run executes cmd on host and returns the remote exit status.
func (s *SSH) Run(ctx context.Context, host, cmd string, stdout, stderr io.Writer) (int, error) {
	args := append(s.base(), host, cmd)
	c := exec.CommandContext(ctx, s.SSHCmd, args...)
	c.Stdout, c.Stderr = stdout, stderr
	err := c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	if err != nil {
		return -1, err
	}
	return 0, nil
}

// Output runs cmd and captures stdout; stderr is returned in the error text.
func (s *SSH) Output(ctx context.Context, host, cmd string) (string, int, error) {
	var out, errb bytes.Buffer
	code, err := s.Run(ctx, host, cmd, &out, &errb)
	if err == nil && code == sshFailure {
		err = fmt.Errorf("ssh %s: %s", host, strings.TrimSpace(errb.String()))
	}
	return out.String(), code, err
}

func (s *SSH) scp(ctx context.Context, from, to string) error {
	args := append(append([]string{"-q"}, s.base()...), from, to)
	out, err := exec.CommandContext(ctx, s.SCPCmd, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("scp %s -> %s: %v %s", from, to, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *SSH) Put(ctx context.Context, host, local, remote string) error {
	return s.scp(ctx, local, host+":"+remote)
}

func (s *SSH) Get(ctx context.Context, host, remote, local string) error {
	return s.scp(ctx, host+":"+remote, local)
}

// ---- remote platform ----

// Platform knows how to address files and quote arguments on one host.
type Platform struct {
	OS, Arch string
}

func (p Platform) Windows() bool { return p.OS == "windows" }

// Quote quotes one argument for the remote shell: POSIX sh, or cmd.exe
// (the default shell of Windows OpenSSH) using CommandLineToArgvW rules.
func (p Platform) Quote(a string) string {
	if p.Windows() {
		return quoteWindows(a)
	}
	return quoteUnix(a)
}

func (p Platform) Join(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = p.Quote(a)
	}
	return strings.Join(q, " ")
}

// Exec turns a home-relative path ("".nexus-nas/x") into something runnable.
func (p Platform) Exec(rel string) string {
	if p.Windows() {
		return strings.ReplaceAll(rel, "/", `\`)
	}
	if strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "~") {
		return quoteUnix(rel)
	}
	return "./" + quoteUnix(rel)
}

func (p Platform) MkdirCmd(rel string) string {
	if p.Windows() {
		d := strings.ReplaceAll(rel, "/", `\`)
		return "if not exist " + d + " mkdir " + d
	}
	return "mkdir -p " + quoteUnix(rel)
}

var unixSafe = regexp.MustCompile(`^[A-Za-z0-9_./:=@%+,-]+$`)

func quoteUnix(a string) string {
	if a != "" && unixSafe.MatchString(a) {
		return a
	}
	return "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
}

func quoteWindows(a string) string {
	if a != "" && !strings.ContainsAny(a, " \t\"&|<>^()%!,;=") {
		return a
	}
	// Same rules as syscall.EscapeArg: backslashes are literal unless they
	// precede a quote, in which case they are doubled.
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for i := 0; i < len(a); i++ {
		c := a[i]
		switch c {
		case '\\':
			slashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, slashes+1))
			slashes = 0
		default:
			slashes = 0
		}
		b.WriteByte(c)
	}
	b.WriteString(strings.Repeat(`\`, slashes))
	b.WriteByte('"')
	return b.String()
}

// Detect finds the remote OS/arch: uname on Unix, PROCESSOR_ARCHITECTURE on Windows.
func Detect(ctx context.Context, s *SSH, host string) (Platform, error) {
	out, code, err := s.Output(ctx, host, "uname -s -m -p")
	if err != nil {
		return Platform{}, err
	}
	if code == 0 {
		if p, ok := parseUname(out); ok {
			return p, nil
		}
		return Platform{}, fmt.Errorf("unsupported platform: %q", strings.TrimSpace(out))
	}
	out, code, err = s.Output(ctx, host, "cmd /c echo %PROCESSOR_ARCHITECTURE%")
	if err != nil {
		return Platform{}, err
	}
	switch strings.ToUpper(strings.TrimSpace(out)) {
	case "AMD64":
		return Platform{"windows", "amd64"}, nil
	case "ARM64":
		return Platform{"windows", "arm64"}, nil
	}
	return Platform{}, fmt.Errorf("cannot detect platform (uname failed, Windows check returned %q, exit %d)", strings.TrimSpace(out), code)
}

func parseUname(out string) (Platform, bool) {
	f := strings.Fields(out)
	if len(f) < 2 {
		return Platform{}, false
	}
	osMap := map[string]string{"linux": "linux", "darwin": "darwin", "freebsd": "freebsd",
		"aix": "aix", "sunos": "solaris", "netbsd": "netbsd", "openbsd": "openbsd"}
	o, ok := osMap[strings.ToLower(f[0])]
	if !ok {
		return Platform{}, false
	}
	m := strings.ToLower(f[1])
	proc := ""
	if len(f) > 2 {
		proc = strings.ToLower(f[2])
	}
	var a string
	switch {
	case o == "aix":
		a = "ppc64" // uname -m is a machine id on AIX
	case m == "x86_64" || m == "amd64" || m == "i86pc":
		a = "amd64"
	case m == "aarch64" || m == "arm64":
		a = "arm64"
	case m == "ppc64le":
		a = "ppc64le"
	case m == "s390x":
		a = "s390x"
	case o == "solaris" && proc == "i386":
		a = "amd64"
	default:
		return Platform{}, false
	}
	return Platform{o, a}, true
}
