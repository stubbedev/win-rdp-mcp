//go:build e2e

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	probeDir      = `C:\Users\Public\win-rdp-mcp-probe`
	probeFileWait = 15 * time.Second
)

type launchProbe struct {
	name    string
	command string
	paste   bool
	del     bool
}

func (p launchProbe) output() string { return filepath.Join(probeDir, p.name+".txt") }

func (p launchProbe) line() string {
	line := p.command + `>` + p.output() + ` 2>&1`
	if p.paste {
		line = strings.Replace(line, "/c ", "/c "+strings.Repeat(" ", max(0, pasteMinRunes-len(line))), 1)
	}
	return line
}

func TestLaunchProbe(t *testing.T) {
	target := e2eTargetFromEnv(t)
	agent := buildAgent(t, t.TempDir())
	if err := os.MkdirAll(probeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	s := startController(t, target, agent, "--no-agent")
	exchange, err := filepath.Glob(filepath.Join(t.ArtifactDir(), "win-rdp-mcp-ctl-*"))
	if err != nil || len(exchange) != 1 {
		t.Fatalf("expected one exchange directory, got %q (%v)", exchange, err)
	}
	if err := copyFile(agent, filepath.Join(exchange[0], agentExeName)); err != nil {
		t.Fatal(err)
	}

	onShare := agentUNCPath + `\` + agentExeName
	for _, p := range []launchProbe{
		{name: "typed-echo", command: `cmd /c echo ok`},
		{name: "typed-echo-del", command: `cmd /c echo ok`, del: true},
		{name: "pasted-echo", command: `cmd /c echo ok`, paste: true},
		{name: "pasted-echo-del", command: `cmd /c echo ok`, paste: true, del: true},
		{name: "typed-dir", command: `cmd /c dir ` + agentUNCPath},
		{name: "typed-agent-help", command: `cmd /c ` + onShare + ` --help`},
		{name: "pasted-agent-help", command: `cmd /c ` + onShare + ` --help`, paste: true},
	} {
		s.runProbe(p)
	}
}

func (s e2eSession) runProbe(p launchProbe) {
	s.t.Helper()
	shot := func(step string) {
		s.saveScreenshot(filepath.Join(s.t.ArtifactDir(), p.name+"-"+step+".jpg"))
	}
	s.ok("Shortcut", map[string]any{"keys": "esc"})
	s.ok("Shortcut", map[string]any{"keys": "win+r"})
	s.ok("Wait", map[string]any{"seconds": 2})
	shot("1-win-r")
	entered := s.ok("Type", map[string]any{"text": p.line()})
	s.ok("Wait", map[string]any{"seconds": 1})
	shot("2-text")
	if p.del {
		s.ok("Shortcut", map[string]any{"keys": "delete"})
	}
	s.ok("Shortcut", map[string]any{"keys": "enter"})
	s.ok("Wait", map[string]any{"seconds": 2})
	shot("3-enter")

	deadline := time.Now().Add(probeFileWait)
	for {
		out, err := os.ReadFile(p.output())
		if err == nil && len(out) > 0 {
			s.t.Logf("probe %s: RAN [%s]: %.300s", p.name, entered, out)
			return
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.t.Logf("probe %s: reading its output: %v", p.name, err)
		}
		if time.Now().After(deadline) {
			s.t.Logf("probe %s: NO OUTPUT within %s [%s], output file error: %v", p.name, probeFileWait, entered, err)
			return
		}
		time.Sleep(time.Second)
	}
}
