package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ronan-s1/cursor-minitoo/internal/config"
	"github.com/ronan-s1/cursor-minitoo/internal/daemon"
	"github.com/ronan-s1/cursor-minitoo/internal/hooks"
	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
	"github.com/ronan-s1/cursor-minitoo/internal/transport"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	subcmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch subcmd {
	case "daemon":
		err = runDaemon(args)
	case "start":
		err = runStart(args)
	case "stop":
		err = runStop(args)
	case "hook":
		// Fail-open: never block Cursor agent turns.
		runHook(args)
		return
	case "ack":
		err = runAck(args)
	case "menubar":
		err = runMenuBar(args)
	case "approve":
		err = runApproveDecision(args, "allow")
	case "deny":
		err = runApproveDecision(args, "deny")
	case "status":
		err = runStatus(args)
	case "send":
		err = runSend(args)
	case "install-hooks":
		err = runInstallHooks(args)
	case "uninstall-hooks":
		err = runUninstallHooks(args)
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n\n", subcmd)
		usage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "minitoo %s: %v\n", subcmd, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `Usage: minitoo <command> [flags]

Commands:
  daemon           Run the background MiniToo display daemon in the foreground
  start            Start the macOS LaunchAgent background daemon
  stop             Stop the background daemon (LaunchAgent or foreground)
  hook             Read a Cursor hook event from stdin and forward to daemon (fail-open; --approve to gate)
  ack              Clear MEETING, APPROVE, DONE, or ERROR state on the display
  menubar          Launch the macOS menu bar status & 1-click Ack button
  approve          Approve the oldest pending MiniToo approval from CLI
  deny             Deny the oldest pending MiniToo approval from CLI
  status           Show current daemon and display state
  send <MODE>      Manually set display mode (MEETING, APPROVE, WORKING, ERROR, DONE, IDLE)
  install-hooks    Safely merge minitoo hooks into ~/.cursor/hooks.json
  uninstall-hooks  Remove minitoo hooks from ~/.cursor/hooks.json
`)
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "Path to config.json")
	address := fs.String("address", "", "MiniToo Bluetooth address (AA:BB:CC:DD:EE:FF)")
	channel := fs.Int("channel", 0, "RFCOMM channel (1..30)")
	socketPath := fs.String("socket", "", "Unix socket path")
	transportPath := fs.String("transport", "", "Path to minitoo-transport binary")
	doneTimeout := fs.Duration("done-timeout", -1, "How long DONE holds before IDLE (e.g. 60s)")
	staleTTL := fs.Duration("stale-ttl", 0, "Stale session eviction TTL (e.g. 5m)")
	debounce := fs.Duration("debounce", -1, "Display update debounce window (e.g. 250ms)")
	zstdCLI := fs.Bool("zstd-cli", false, "Use zstd CLI instead of pure-Go zstd")
	dryRun := fs.Bool("dry-run", false, "Render frames without connecting to Bluetooth")
	noCalendar := fs.Bool("no-calendar", false, "Disable Apple Calendar meeting alerts")
	calendarPath := fs.String("calendar-path", "", "Path to minitoo-calendar binary")
	calendarLead := fs.Duration("calendar-lead", 0, "How early before a meeting to alert (e.g. 1m)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	if *address != "" {
		cfg.Address = *address
	}
	if *channel != 0 {
		cfg.Channel = *channel
	}
	if *socketPath != "" {
		cfg.SocketPath = config.ExpandHome(*socketPath)
	}
	if *transportPath != "" {
		cfg.TransportPath = config.ExpandHome(*transportPath)
	}
	if *doneTimeout >= 0 {
		cfg.DoneTimeout = config.Duration{Duration: *doneTimeout}
	}
	if *staleTTL > 0 {
		cfg.StaleTTL = config.Duration{Duration: *staleTTL}
	}
	if *debounce >= 0 {
		cfg.Debounce = config.Duration{Duration: *debounce}
	}
	if *zstdCLI {
		cfg.UseZstdCLI = true
	}
	if *dryRun {
		cfg.DryRun = true
	}
	if *noCalendar {
		cfg.CalendarEnabled = false
	}
	if *calendarPath != "" {
		cfg.CalendarPath = config.ExpandHome(*calendarPath)
	}
	if *calendarLead > 0 {
		cfg.CalendarLead = config.Duration{Duration: *calendarLead}
	}

	if err := cfg.Validate(); err != nil {
		return err
	}

	logger := log.New(os.Stderr, "minitoo: ", log.LstdFlags)

	var tr transport.Transport
	if cfg.DryRun {
		tr = transport.NewDryRunTransport(logger)
	} else {
		tr = transport.NewRFCOMMTransport(transport.RFCOMMOptions{
			BinaryPath: cfg.TransportPath,
			Address:    cfg.Address,
			Channel:    cfg.Channel,
			Logger:     logger,
		})
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	d := daemon.New(cfg, tr, logger)
	return d.Run(ctx)
}

func runHook(args []string) {
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgPath := fs.String("config", "", "")
	socketPath := fs.String("socket", "", "")
	timeout := fs.Duration("timeout", 50*time.Millisecond, "")
	approve := fs.Bool("approve", false, "")
	_ = fs.Parse(args)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return
	}
	sock := cfg.SocketPath
	if *socketPath != "" {
		sock = config.ExpandHome(*socketPath)
	}

	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 1024*1024))
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		return
	}
	var ev protocol.HookEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return
	}

	// Approval hooks print no decision so Cursor applies its normal policy and shows its own card.
	reqType := protocol.RequestHook
	if *approve {
		reqType = protocol.RequestCardPending
	}
	_, _ = daemon.SendRequest(sock, protocol.Request{
		Type: reqType,
		Hook: &ev,
	}, *timeout)
}

func runApproveDecision(args []string, decision string) error {
	fs := flag.NewFlagSet(decision, flag.ContinueOnError)
	cfgPath := fs.String("config", "", "Path to config.json")
	socketPath := fs.String("socket", "", "Unix socket path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sock, err := resolveSocket(*cfgPath, *socketPath)
	if err != nil {
		return err
	}
	resp, err := daemon.SendRequest(sock, protocol.Request{
		Type:     protocol.RequestApproveDecision,
		Decision: decision,
	}, 1*time.Second)
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}
	fmt.Printf("resolved approval: %s\n", resp.Decision)
	return nil
}

func runMenuBar(args []string) error {
	fs := flag.NewFlagSet("menubar", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "Path to config.json")
	socketPath := fs.String("socket", "", "Unix socket path")
	menubarPath := fs.String("menubar-path", "", "Path to minitoo-menubar binary")
	foreground := fs.Bool("foreground", false, "Run menu bar app in foreground")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sock, err := resolveSocket(*cfgPath, *socketPath)
	if err != nil {
		return err
	}
	binPath, err := resolveMenuBarBinary(config.ExpandHome(*menubarPath))
	if err != nil {
		return err
	}
	if *foreground {
		return syscall.Exec(binPath, []string{binPath, "--socket", sock}, os.Environ())
	}
	cmd := exec.Command(binPath, "--socket", sock)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", binPath, err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	fmt.Printf("started minitoo-menubar (pid %d)\n", pid)
	return nil
}

func resolveMenuBarBinary(configured string) (string, error) {
	if configured != "" {
		if _, err := os.Stat(configured); err == nil {
			return configured, nil
		}
		return "", fmt.Errorf("configured menubar binary not found: %s", configured)
	}
	if exe, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(exe), "minitoo-menubar")
		if _, err := os.Stat(sibling); err == nil {
			return sibling, nil
		}
	}
	if p, err := exec.LookPath("minitoo-menubar"); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("minitoo-menubar binary not found (run `make install` or pass --menubar-path)")
}

func runAck(args []string) error {
	fs := flag.NewFlagSet("ack", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "Path to config.json")
	socketPath := fs.String("socket", "", "Unix socket path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sock, err := resolveSocket(*cfgPath, *socketPath)
	if err != nil {
		return err
	}
	resp, err := daemon.SendRequest(sock, protocol.Request{Type: protocol.RequestAck}, 1*time.Second)
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}
	if resp.Snapshot != nil {
		fmt.Printf("mode=%s active_agents=%d workspace=%s\n", resp.Snapshot.Mode, resp.Snapshot.ActiveAgents, resp.Snapshot.Workspace)
	}
	return nil
}

func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "Path to config.json")
	socketPath := fs.String("socket", "", "Unix socket path")
	asJSON := fs.Bool("json", false, "Print status as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sock, err := resolveSocket(*cfgPath, *socketPath)
	if err != nil {
		return err
	}
	resp, err := daemon.SendRequest(sock, protocol.Request{Type: protocol.RequestStatus}, 1*time.Second)
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(resp.Snapshot)
	}
	s := resp.Snapshot
	if s == nil {
		fmt.Println("mode=IDLE")
		return nil
	}
	fmt.Printf("mode=%s active_agents=%d sessions=%d workspace=%q connected=%v dry_run=%v\n",
		s.Mode, s.ActiveAgents, s.Sessions, s.Workspace, s.Connected, s.DryRun)
	return nil
}

func runSend(args []string) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "Path to config.json")
	socketPath := fs.String("socket", "", "Unix socket path")
	workspace := fs.String("workspace", "", "Workspace label to render")
	detail := fs.String("detail", "", "Optional detail subline")
	model := fs.String("model", "", "Model name/family (claude, gemini, grok, gpt, muse, kimi, glm, cursor)")
	agents := fs.Int("agents", 1, "Active agent count (for WORKING)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: minitoo send [flags] <MEETING|APPROVE|WORKING|ERROR|DONE|IDLE>")
	}
	mode, ok := protocol.ParseMode(fs.Arg(0))
	if !ok {
		return fmt.Errorf("invalid mode %q (expected MEETING, APPROVE, WORKING, ERROR, DONE, or IDLE)", fs.Arg(0))
	}
	sock, err := resolveSocket(*cfgPath, *socketPath)
	if err != nil {
		return err
	}
	resp, err := daemon.SendRequest(sock, protocol.Request{
		Type:        protocol.RequestSend,
		Mode:        mode,
		Model:       *model,
		Workspace:   *workspace,
		Detail:      *detail,
		ActiveCount: *agents,
	}, 1*time.Second)
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}
	if resp.Snapshot != nil {
		fmt.Printf("mode=%s active_agents=%d workspace=%q\n", resp.Snapshot.Mode, resp.Snapshot.ActiveAgents, resp.Snapshot.Workspace)
	}
	return nil
}

func runInstallHooks(args []string) error {
	fs := flag.NewFlagSet("install-hooks", flag.ContinueOnError)
	path := fs.String("path", hooks.DefaultHooksPath(), "Path to Cursor hooks.json")
	command := fs.String("command", "minitoo hook", "Hook command to register")
	withApprove := fs.Bool("approve", false, "Also register beforeShellExecution and beforeMCPExecution approval hooks")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := config.ExpandHome(*path)
	if err := hooks.Install(target, *command); err != nil {
		return err
	}
	if *withApprove {
		if err := hooks.InstallApprovalHooks(target, *command+" --approve", 5); err != nil {
			return err
		}
		fmt.Printf("installed minitoo status + approval hooks into %s\n", target)
		return nil
	}
	fmt.Printf("installed minitoo hooks into %s\n", target)
	return nil
}

func runUninstallHooks(args []string) error {
	fs := flag.NewFlagSet("uninstall-hooks", flag.ContinueOnError)
	path := fs.String("path", hooks.DefaultHooksPath(), "Path to Cursor hooks.json")
	command := fs.String("command", "minitoo hook", "Hook command to remove")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := hooks.Uninstall(config.ExpandHome(*path), *command); err != nil {
		return err
	}
	fmt.Printf("removed minitoo hooks from %s\n", config.ExpandHome(*path))
	return nil
}

func resolveSocket(cfgPath, override string) (string, error) {
	if override != "" {
		return config.ExpandHome(override), nil
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return "", err
	}
	return cfg.SocketPath, nil
}

const (
	launchAgentLabel        = "com.ronans1.cursor-minitoo"
	menubarLaunchAgentLabel = "com.ronans1.cursor-minitoo.menubar"
)

func launchAgentPathFor(label string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return label + ".plist"
	}
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist")
}

func launchAgentPath() string {
	return launchAgentPathFor(launchAgentLabel)
}

func runStart(args []string) error {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}

	plistPath := launchAgentPath()
	if _, err := os.Stat(plistPath); os.IsNotExist(err) {
		if err := writeDefaultPlist(plistPath); err != nil {
			return err
		}
	}

	domain := fmt.Sprintf("gui/%d", os.Getuid())
	// Bootout first in case a stale registration exists; ignore errors.
	_ = exec.Command("launchctl", "bootout", domain, plistPath).Run()

	cmd := exec.Command("launchctl", "bootstrap", domain, plistPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl bootstrap failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	fmt.Printf("started %s (%s)\n", launchAgentLabel, plistPath)

	if _, err := resolveMenuBarBinary(""); err == nil {
		mbPlist := launchAgentPathFor(menubarLaunchAgentLabel)
		if err := writeMenuBarPlist(mbPlist); err != nil {
			return err
		}
		_ = exec.Command("launchctl", "bootout", domain, mbPlist).Run()
		mbCmd := exec.Command("launchctl", "bootstrap", domain, mbPlist)
		if out, err := mbCmd.CombinedOutput(); err != nil {
			return fmt.Errorf("launchctl bootstrap menubar failed: %w: %s", err, strings.TrimSpace(string(out)))
		}
		fmt.Printf("started %s (%s)\n", menubarLaunchAgentLabel, mbPlist)
	}
	return nil
}

func runStop(args []string) error {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "Path to config.json")
	socketPath := fs.String("socket", "", "Unix socket path")
	if err := fs.Parse(args); err != nil {
		return err
	}

	stoppedAny := false
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	for _, label := range []string{menubarLaunchAgentLabel, launchAgentLabel} {
		plistPath := launchAgentPathFor(label)
		if _, err := os.Stat(plistPath); err == nil {
			if err := exec.Command("launchctl", "bootout", domain, plistPath).Run(); err == nil {
				fmt.Printf("stopped LaunchAgent %s\n", label)
				stoppedAny = true
			}
		}
	}

	if sock, err := resolveSocket(*cfgPath, *socketPath); err == nil {
		if resp, err := daemon.SendRequest(sock, protocol.Request{Type: protocol.RequestShutdown}, 500*time.Millisecond); err == nil && resp.OK {
			fmt.Println("stopped running minitoo daemon")
			stoppedAny = true
		}
	}

	if !stoppedAny {
		fmt.Println("minitoo daemon is not running")
	}
	return nil
}

func writeMenuBarPlist(plistPath string) error {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return fmt.Errorf("resolve home dir: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		exe = filepath.Join(home, "bin", "minitoo")
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		return fmt.Errorf("create LaunchAgents dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".minitoo"), 0o700); err != nil {
		return fmt.Errorf("create ~/.minitoo dir: %w", err)
	}
	uidDir := filepath.Dir(exe)
	content := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>%s</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
        <string>menubar</string>
        <string>--foreground</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <dict>
        <key>SuccessfulExit</key>
        <false/>
    </dict>
    <key>LimitLoadToSessionType</key>
    <string>Aqua</string>
    <key>StandardOutPath</key>
    <string>%s/.minitoo/menubar.log</string>
    <key>StandardErrorPath</key>
    <string>%s/.minitoo/menubar.err.log</string>
    <key>EnvironmentVariables</key>
    <dict>
        <key>PATH</key>
        <string>%s:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>
    </dict>
</dict>
</plist>
`, menubarLaunchAgentLabel, exe, home, home, uidDir)
	return os.WriteFile(plistPath, []byte(content), 0o644)
}

func writeDefaultPlist(plistPath string) error {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return fmt.Errorf("resolve home dir: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		exe = filepath.Join(home, "bin", "minitoo")
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		return fmt.Errorf("create LaunchAgents dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".minitoo"), 0o700); err != nil {
		return fmt.Errorf("create ~/.minitoo dir: %w", err)
	}
	uidDir := filepath.Dir(exe)
	content := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>%s</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
        <string>daemon</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
    <key>StandardOutPath</key>
    <string>%s/.minitoo/daemon.log</string>
    <key>StandardErrorPath</key>
    <string>%s/.minitoo/daemon.err.log</string>
    <key>EnvironmentVariables</key>
    <dict>
        <key>PATH</key>
        <string>%s:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>
    </dict>
</dict>
</plist>
`, launchAgentLabel, exe, home, home, uidDir)
	return os.WriteFile(plistPath, []byte(content), 0o644)
}
