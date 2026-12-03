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
  ack              Clear DONE or ERROR state on the display
  approve          Approve the oldest pending MiniToo approval from CLI
  deny             Deny the oldest pending MiniToo approval from CLI
  status           Show current daemon and display state
  send <MODE>      Manually set display mode (WORKING, ERROR, DONE, IDLE)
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
	agents := fs.Int("agents", 1, "Active agent count (for WORKING)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: minitoo send [flags] <WORKING|ERROR|DONE|IDLE>")
	}
	mode, ok := protocol.ParseMode(fs.Arg(0))
	if !ok {
		return fmt.Errorf("invalid mode %q (expected WORKING, ERROR, DONE, or IDLE)", fs.Arg(0))
	}
	sock, err := resolveSocket(*cfgPath, *socketPath)
	if err != nil {
		return err
	}
	resp, err := daemon.SendRequest(sock, protocol.Request{
		Type:        protocol.RequestSend,
		Mode:        mode,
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

const launchAgentLabel = "com.ronans1.cursor-minitoo"

func launchAgentPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return launchAgentLabel + ".plist"
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist")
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
	plistPath := launchAgentPath()
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	if _, err := os.Stat(plistPath); err == nil {
		if err := exec.Command("launchctl", "bootout", domain, plistPath).Run(); err == nil {
			fmt.Printf("stopped LaunchAgent %s\n", launchAgentLabel)
			stoppedAny = true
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
