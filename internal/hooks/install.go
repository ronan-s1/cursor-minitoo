package hooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// EventNames is the ordered list of Cursor hook events wired to `minitoo hook`.
var EventNames = []string{
	"beforeSubmitPrompt",
	"preToolUse",
	"postToolUse",
	"postToolUseFailure",
	"subagentStart",
	"subagentStop",
	"afterShellExecution",
	"afterMCPExecution",
	"stop",
	"sessionEnd",
}

// ApprovalEventNames is the list of Cursor permission-gating hooks for `--approve`.
var ApprovalEventNames = []string{
	"beforeShellExecution",
	"beforeMCPExecution",
}

// InstallApprovalHooks merges `minitoo hook --approve` into beforeShellExecution and beforeMCPExecution.
func InstallApprovalHooks(hooksPath, command string, timeoutSec int) error {
	if hooksPath == "" {
		hooksPath = DefaultHooksPath()
	}
	if strings.TrimSpace(command) == "" {
		command = "minitoo hook --approve"
	}
	if timeoutSec <= 0 {
		timeoutSec = 60
	}

	root, hooksMap, err := loadHooksFile(hooksPath)
	if err != nil {
		return err
	}

	for _, event := range ApprovalEventNames {
		entries := hooksMap[event]
		if !containsCommand(entries, command) {
			entries = append(entries, map[string]any{
				"command": command,
				"timeout": timeoutSec,
			})
		}
		hooksMap[event] = entries
	}

	root["hooks"] = hooksMap
	if _, ok := root["version"]; !ok {
		root["version"] = 1
	}
	return writeHooksFile(hooksPath, root)
}

// DefaultHooksPath returns ~/.cursor/hooks.json.
func DefaultHooksPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "hooks.json"
	}
	return filepath.Join(home, ".cursor", "hooks.json")
}

// Install idempotently merges `command` (default "minitoo hook") into hooksPath
// while preserving all existing unrelated hook entries and top-level fields.
func Install(hooksPath, command string) error {
	if hooksPath == "" {
		hooksPath = DefaultHooksPath()
	}
	if strings.TrimSpace(command) == "" {
		command = "minitoo hook"
	}

	root, hooksMap, err := loadHooksFile(hooksPath)
	if err != nil {
		return err
	}

	for _, event := range EventNames {
		entries := hooksMap[event]
		if !containsCommand(entries, command) {
			entries = append(entries, map[string]any{"command": command})
		}
		hooksMap[event] = entries
	}

	root["hooks"] = hooksMap
	if _, ok := root["version"]; !ok {
		root["version"] = 1
	}
	return writeHooksFile(hooksPath, root)
}

// Uninstall removes entries matching `command` (or containing "minitoo hook") from hooksPath
// while preserving all unrelated hooks.
func Uninstall(hooksPath, command string) error {
	if hooksPath == "" {
		hooksPath = DefaultHooksPath()
	}
	if strings.TrimSpace(command) == "" {
		command = "minitoo hook"
	}

	if _, err := os.Stat(hooksPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}

	root, hooksMap, err := loadHooksFile(hooksPath)
	if err != nil {
		return err
	}

	for event, entries := range hooksMap {
		filtered := make([]any, 0, len(entries))
		for _, entry := range entries {
			if matchesUninstallCommand(entry, command) {
				continue
			}
			filtered = append(filtered, entry)
		}
		if len(filtered) == 0 {
			delete(hooksMap, event)
		} else {
			hooksMap[event] = filtered
		}
	}

	root["hooks"] = hooksMap
	return writeHooksFile(hooksPath, root)
}

func loadHooksFile(path string) (map[string]any, map[string][]any, error) {
	root := map[string]any{"version": 1}
	hooksMap := make(map[string][]any)

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return root, hooksMap, nil
		}
		return nil, nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return root, hooksMap, nil
	}

	if err := json.Unmarshal(data, &root); err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if rawHooks, ok := root["hooks"]; ok && rawHooks != nil {
		hm, ok := rawHooks.(map[string]any)
		if !ok {
			return nil, nil, fmt.Errorf("unexpected hooks field type in %s", path)
		}
		for k, v := range hm {
			list, ok := v.([]any)
			if !ok {
				return nil, nil, fmt.Errorf("unexpected hook entry list type for %q in %s", k, path)
			}
			hooksMap[k] = list
		}
	}
	return root, hooksMap, nil
}

func writeHooksFile(path string, root map[string]any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create dir for %s: %w", path, err)
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal hooks.json: %w", err)
	}
	out = append(out, '\n')

	mode := os.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat %s: %w", path, err)
	}

	tmpFile, err := os.CreateTemp(dir, ".hooks-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp hooks file: %w", err)
	}
	tmp := tmpFile.Name()
	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmp)
	}
	if _, err := tmpFile.Write(out); err != nil {
		cleanup()
		return fmt.Errorf("write temp hooks file: %w", err)
	}
	if err := tmpFile.Chmod(mode); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp hooks file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("close temp hooks file: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

func containsCommand(entries []any, command string) bool {
	for _, entry := range entries {
		if matchesInstallCommand(entry, command) {
			return true
		}
	}
	return false
}

func entryCommand(entry any) (string, bool) {
	m, ok := entry.(map[string]any)
	if !ok {
		return "", false
	}
	cmd, ok := m["command"].(string)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(cmd), true
}

func isMinitooBinary(token string) bool {
	return token == "minitoo" || strings.HasSuffix(token, "/minitoo")
}

func matchesInstallCommand(entry any, command string) bool {
	cmd, ok := entryCommand(entry)
	if !ok {
		return false
	}
	target := strings.TrimSpace(command)
	if cmd == target {
		return true
	}
	cmdFields := strings.Fields(cmd)
	targetFields := strings.Fields(target)
	if len(cmdFields) != len(targetFields) || len(cmdFields) < 2 {
		return false
	}
	if !isMinitooBinary(targetFields[0]) || !isMinitooBinary(cmdFields[0]) || targetFields[1] != "hook" {
		return false
	}
	for i := 1; i < len(cmdFields); i++ {
		if cmdFields[i] != targetFields[i] {
			return false
		}
	}
	return true
}

func matchesUninstallCommand(entry any, command string) bool {
	cmd, ok := entryCommand(entry)
	if !ok {
		return false
	}
	target := strings.TrimSpace(command)
	if cmd == target || cmd == target+" --approve" {
		return true
	}
	targetFields := strings.Fields(target)
	cmdFields := strings.Fields(cmd)
	if len(targetFields) == 2 && isMinitooBinary(targetFields[0]) && targetFields[1] == "hook" {
		if len(cmdFields) == 2 && isMinitooBinary(cmdFields[0]) && cmdFields[1] == "hook" {
			return true
		}
		if len(cmdFields) == 3 && isMinitooBinary(cmdFields[0]) && cmdFields[1] == "hook" && cmdFields[2] == "--approve" {
			return true
		}
	}
	return false
}
