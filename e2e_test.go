//go:build e2e

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type e2eTarget struct {
	host, user, passFile, certSHA256 string
}

func e2eTargetFromEnv(t *testing.T) e2eTarget {
	t.Helper()
	target := e2eTarget{
		host:     os.Getenv("WIN_RDP_E2E_TARGET"),
		user:     os.Getenv("WIN_RDP_E2E_USER"),
		passFile: os.Getenv("WIN_RDP_E2E_PASS_FILE"),

		certSHA256: os.Getenv("WIN_RDP_E2E_TLS_CERT_SHA256"),
	}
	if target.host == "" || target.user == "" || target.passFile == "" {
		t.Fatal("set WIN_RDP_E2E_TARGET, WIN_RDP_E2E_USER and WIN_RDP_E2E_PASS_FILE to the Windows machine to run against")
	}
	return target
}

func buildAgent(t *testing.T, dir string) string {
	t.Helper()
	exe := filepath.Join(dir, "win-rdp-mcp.exe")
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags", "-s -w", "-o", exe, ".")
	cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building the Windows agent: %v\n%s", err, out)
	}
	return exe
}

type e2eSession struct {
	t       *testing.T
	session *mcp.ClientSession
}

func (s e2eSession) call(name string, args map[string]any) *mcp.CallToolResult {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	res, err := s.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		s.t.Fatalf("%s: %v", name, err)
	}
	return res
}

func (s e2eSession) ok(name string, args map[string]any) string {
	s.t.Helper()
	res := s.call(name, args)
	text := e2eText(res)
	if res.IsError {
		s.t.Fatalf("%s failed: %s", name, text)
	}
	return text
}

func e2eText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func e2eImage(res *mcp.CallToolResult) ([]byte, bool) {
	for _, c := range res.Content {
		if img, ok := c.(*mcp.ImageContent); ok && len(img.Data) > 0 {
			return img.Data, true
		}
	}
	return nil, false
}

func startController(t *testing.T, target e2eTarget, agent string) e2eSession {
	t.Helper()
	logPath := filepath.Join(t.ArtifactDir(), "controller.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := logFile.Close(); err != nil {
			t.Errorf("closing the controller log: %v", err)
		}
		if !t.Failed() {
			return
		}
		log, err := os.ReadFile(logPath)
		if err != nil {
			t.Errorf("reading the controller log: %v", err)
		}
		t.Logf("controller log:\n%s", log)
	})

	args := []string{"control", "--target", target.host, "--user", target.user,
		"--pass-file", target.passFile, "--agent-exe", agent, "--enable-all", "--debug"}
	if target.certSHA256 != "" {
		args = append(args, "--tls-cert-sha256", target.certSHA256)
	}
	cmd := exec.Command(os.Args[0], args...)
	evidence := t.ArtifactDir()
	cmd.Env = append(os.Environ(), smokeServerEnv+"=1", "TMP="+evidence, "TMPDIR="+evidence)
	cmd.Stderr = logFile
	client := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("starting the controller: %v", err)
	}
	s := e2eSession{t: t, session: session}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Errorf("stopping the controller: %v", err)
		}
	})
	t.Cleanup(func() {
		if t.Failed() {
			s.saveScreenshot(filepath.Join(t.ArtifactDir(), "failure.jpg"))
		}
	})

	res := s.call("Snapshot", nil)
	if _, ok := e2eImage(res); res.IsError || !ok {
		t.Fatalf("Snapshot: %s", e2eText(res))
	}
	return s
}

func (s e2eSession) saveScreenshot(path string) {
	s.t.Helper()
	res := s.call("Snapshot", nil)
	img, ok := e2eImage(res)
	if !ok {
		s.t.Errorf("no screenshot of the failed session: %s", e2eText(res))
		return
	}
	if err := os.WriteFile(path, img, 0o644); err != nil {
		s.t.Error(err)
	}
}

const (
	firstLogonWait  = 2 * time.Minute
	firstLogonRetry = 5 * time.Second
)

func (s e2eSession) awaitAgent() {
	s.t.Helper()
	deadline := time.Now().Add(firstLogonWait)
	for {
		res := s.call("GetSystemInfo", nil)
		if !res.IsError {
			return
		}
		if time.Now().After(deadline) {
			s.t.Errorf("the in-session agent did not start within %s of the logon: %s", firstLogonWait, e2eText(res))
			s.showShareInSession()
			s.t.FailNow()
		}
		s.t.Logf("agent not up yet: %s", e2eText(res))
		time.Sleep(firstLogonRetry)
	}
}

func (s e2eSession) showShareInSession() {
	s.t.Helper()
	s.ok("Shortcut", map[string]any{"keys": "win+r"})
	s.ok("Wait", map[string]any{"seconds": 2})
	s.ok("Type", map[string]any{"text": `cmd /k net use & net view \\tsclient & dir ` + agentUNCPath})
	s.ok("Shortcut", map[string]any{"keys": "enter"})
	s.ok("Wait", map[string]any{"seconds": 10})
}

func TestEndToEndRedirectedDrive(t *testing.T) {
	target := e2eTargetFromEnv(t)
	agent := buildAgent(t, t.TempDir())
	binary, err := os.ReadFile(agent)
	if err != nil {
		t.Fatal(err)
	}
	s := startController(t, target, agent)
	s.awaitAgent()

	who := s.ok("Shell", map[string]any{"command": "'user=' + $env:USERNAME + ' build=' + [Environment]::OSVersion.Version.Build"})
	t.Logf("agent answered from the session: %s", who)
	if !strings.Contains(strings.ToLower(who), "user="+strings.ToLower(target.user)+" ") {
		t.Fatalf("Shell did not run as %s: %s", target.user, who)
	}

	listing := s.ok("Shell", map[string]any{
		"command": "Get-ChildItem -Force -LiteralPath " + psQuote(agentUNCPath) + " | ForEach-Object { '{0} {1}' -f $_.Name, $_.Length }",
	})
	t.Logf("%s lists: %s", agentUNCPath, listing)
	if want := fmt.Sprintf("%s %d", agentExeName, len(binary)); !strings.Contains(listing, want) {
		t.Fatalf("%s does not list %q: %s", agentUNCPath, want, listing)
	}

	hash := s.ok("Shell", map[string]any{
		"command": "(Get-FileHash -Algorithm SHA256 -LiteralPath " + psQuote(agentUNCPath+`\`+agentExeName) + ").Hash",
		"timeout": 120,
	})
	if want := fmt.Sprintf("%X", sha256.Sum256(binary)); !strings.Contains(hash, want) {
		t.Fatalf("%s read back through %s has another SHA-256 than %s: %s", agentExeName, agentUNCPath, want, hash)
	}
}

func TestEndToEnd(t *testing.T) {
	target := e2eTargetFromEnv(t)
	dir := t.TempDir()
	s := startController(t, target, buildAgent(t, dir))

	if info := s.ok("GetSystemInfo", nil); !strings.Contains(info, "**Controller:**") || !strings.Contains(info, "**win-rdp-mcp:**") {
		t.Fatalf("GetSystemInfo lacks the version lines:\n%s", info)
	}
	if out := s.ok("Shell", map[string]any{"command": "'e2e ' + (6*7)"}); !strings.Contains(out, "e2e 42") {
		t.Fatalf("Shell: %s", out)
	}
	if out := s.ok("Shell", map[string]any{"command": "'45°F ünïcode ✓'"}); !strings.Contains(out, "45°F ünïcode ✓") {
		t.Fatalf("non-ASCII Shell output was mangled: %s", out)
	}

	s.ok("App", map[string]any{"name": "notepad.exe"})
	s.ok("Wait", map[string]any{"seconds": 3})
	s.ok("Shortcut", map[string]any{"keys": "ctrl+n"})
	listing := s.ok("Snapshot", map[string]any{"use_vision": false})
	if !strings.Contains(listing, "Click takes element=N") {
		t.Fatalf("Snapshot listed no elements:\n%s", listing)
	}
	long := strings.Repeat("pasted text ", 20) + "END"
	if out := s.ok("Type", map[string]any{"text": long}); !strings.HasPrefix(out, "Pasted") {
		t.Fatalf("long single-line text was not pasted: %s", out)
	}
	if out := s.ok("Type", map[string]any{"text": " typed !@#"}); !strings.HasPrefix(out, "Typed") {
		t.Fatalf("short text was not typed: %s", out)
	}
	if res := s.call("Click", map[string]any{"element": 999}); !res.IsError {
		t.Fatal("clicking a missing element succeeded")
	}

	payload := make([]byte, 5<<20)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	up := filepath.Join(dir, "up.bin")
	down := filepath.Join(dir, "down.bin")
	if err := os.WriteFile(up, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	remote := `C:\Users\` + target.user + `\win-rdp-mcp-e2e.bin`
	s.ok("FileUpload", map[string]any{"path": remote, "local_path": up})
	s.ok("FileDownload", map[string]any{"path": remote, "local_path": down})
	if got, err := os.ReadFile(down); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("the file round trip differs (%v)", err)
	}

	s.ok("ReconnectSession", map[string]any{"force": true})
	if out := s.ok("Shell", map[string]any{"command": "'after reconnect'"}); !strings.Contains(out, "after reconnect") {
		t.Fatalf("the agent did not recover after a reconnect: %s", out)
	}
}
