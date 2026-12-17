package server

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/creack/pty"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// pinnedAlgorithms lists the host key types recorded for addr in known_hosts. Without it the
// server may offer a key type we did not pin first, which looks like a key mismatch.
func pinnedAlgorithms(path, addr string) []string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil
	}
	want := host
	if port != "22" {
		want = "[" + host + "]:" + port
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var algs []string
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || strings.HasPrefix(line, "#") {
			continue
		}
		for _, h := range strings.Split(f[0], ",") {
			if h != want {
				continue
			}
			switch f[1] {
			case ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521:
				algs = append(algs, f[1])
			case ssh.KeyAlgoRSA:
				algs = append(algs, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
			}
		}
	}
	return algs
}

// sshShell is an interactive login shell on a target over SSH.
type sshShell struct {
	client  *ssh.Client
	session *ssh.Session
	in      io.WriteCloser
	out     io.Reader
}

func dialSSH(cfg Config, t Target, cols, rows int) (shell, error) {
	keyBytes, err := os.ReadFile(cfg.KeyPath)
	if err != nil {
		return nil, fmt.Errorf("read ssh key: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(keyBytes)
	if err != nil {
		return nil, fmt.Errorf("parse ssh key: %w", err)
	}
	hostKeys, err := knownhosts.New(cfg.KnownHosts)
	if err != nil {
		return nil, fmt.Errorf("known hosts: %w", err)
	}
	client, err := ssh.Dial("tcp", t.Addr, &ssh.ClientConfig{
		User:            t.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: hostKeys, // refuses a machine whose key is not pinned
		// Ask for the key type that is pinned, or the server may offer another type and look like a mismatch.
		HostKeyAlgorithms: pinnedAlgorithms(cfg.KnownHosts, t.Addr),
		Timeout:           8 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", t.Name, err)
	}
	sess, err := client.NewSession()
	if err != nil {
		client.Close()
		return nil, err
	}
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 38400, ssh.TTY_OP_OSPEED: 38400}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		client.Close()
		return nil, err
	}
	in, _ := sess.StdinPipe()
	out, _ := sess.StdoutPipe() // with a pty the server merges stderr into stdout
	if err := sess.Shell(); err != nil {
		client.Close()
		return nil, err
	}
	return &sshShell{client: client, session: sess, in: in, out: out}, nil
}

func (s *sshShell) Read(p []byte) (int, error)  { return s.out.Read(p) }
func (s *sshShell) Write(p []byte) (int, error) { return s.in.Write(p) }
func (s *sshShell) Resize(cols, rows int) error { return s.session.WindowChange(rows, cols) }
func (s *sshShell) Close() error {
	_ = s.session.Close()
	return s.client.Close()
}

// localShell runs a shell on the machine the server itself runs on. It exists
// for developing the website on a laptop and is off unless LAB_ALLOW_LOCAL=1.
type localShell struct {
	f   *os.File
	cmd *exec.Cmd
}

func startLocal(cols, rows int) (shell, error) {
	sh := os.Getenv("SHELL")
	if sh == "" {
		sh = "/bin/bash"
	}
	cmd := exec.Command(sh, "-l")
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, err
	}
	return &localShell{f: f, cmd: cmd}, nil
}

func (l *localShell) Read(p []byte) (int, error)  { return l.f.Read(p) }
func (l *localShell) Write(p []byte) (int, error) { return l.f.Write(p) }
func (l *localShell) Resize(cols, rows int) error {
	return pty.Setsize(l.f, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}
func (l *localShell) Close() error {
	_ = l.f.Close()
	if l.cmd.Process != nil {
		_ = l.cmd.Process.Kill()
	}
	_, _ = l.cmd.Process.Wait()
	return nil
}
