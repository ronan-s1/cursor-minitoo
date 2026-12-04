package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestInstallPreservesExistingAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")

	existing := `{
  "version": 1,
  "hooks": {
    "preToolUse": [
      {
        "command": "rtk hook cursor",
        "matcher": "Shell"
      }
    ]
  }
}
`
	if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
		t.Fatalf("write existing hooks.json: %v", err)
	}

	if err := Install(path, "minitoo hook"); err != nil {
		t.Fatalf("first Install: %v", err)
	}
	if err := Install(path, "minitoo hook"); err != nil {
		t.Fatalf("second Install: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read hooks.json: %v", err)
	}
	var parsed struct {
		Version int                         `json:"version"`
		Hooks   map[string][]map[string]any `json:"hooks"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal hooks.json: %v", err)
	}

	// preToolUse must have rtk hook cursor (with matcher) + 1 minitoo hook (no duplicates).
	pre := parsed.Hooks["preToolUse"]
	if len(pre) != 2 {
		t.Fatalf("expected 2 preToolUse entries, got %d: %+v", len(pre), pre)
	}
	if pre[0]["command"] != "rtk hook cursor" || pre[0]["matcher"] != "Shell" {
		t.Fatalf("existing rtk hook was modified: %+v", pre[0])
	}
	if pre[1]["command"] != "minitoo hook" {
		t.Fatalf("expected minitoo hook entry, got %+v", pre[1])
	}

	// All expected events must be registered.
	for _, ev := range EventNames {
		if len(parsed.Hooks[ev]) == 0 {
			t.Fatalf("missing hook event %s", ev)
		}
	}

	// Uninstall should remove only minitoo hook and leave rtk hook cursor intact.
	if err := Uninstall(path, "minitoo hook"); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("read after uninstall: %v", err)
	}
	parsed.Hooks = nil
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal after uninstall: %v", err)
	}
	if len(parsed.Hooks) != 1 || len(parsed.Hooks["preToolUse"]) != 1 {
		t.Fatalf("expected only rtk hook remaining, got %+v", parsed.Hooks)
	}
	if parsed.Hooks["preToolUse"][0]["command"] != "rtk hook cursor" {
		t.Fatalf("rtk hook lost after uninstall: %+v", parsed.Hooks["preToolUse"][0])
	}
}

func TestInstallAndUninstallCommandMatching(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")

	existing := `{
  "version": 1,
  "hooks": {
    "beforeShellExecution": [
      {"command": "echo /opt/bin/minitoo hook --approve"},
      {"command": "minitoo hook --approve"}
    ]
  }
}
`
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatalf("write existing: %v", err)
	}

	// Unrelated echo command must NOT suppress installation and must survive uninstall,
	// while legacy `minitoo hook --approve` entries are cleaned up on uninstall.
	if err := Install(path, "minitoo hook"); err != nil {
		t.Fatalf("Install: %v", err)
	}

	// Verify 0600 permissions were preserved.
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat hooks.json: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Fatalf("expected permissions 0600 preserved, got %04o", got)
	}

	if err := Uninstall(path, "minitoo hook"); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read hooks.json: %v", err)
	}
	var parsed struct {
		Hooks map[string][]map[string]any `json:"hooks"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(parsed.Hooks["beforeShellExecution"]) != 1 || parsed.Hooks["beforeShellExecution"][0]["command"] != "echo /opt/bin/minitoo hook --approve" {
		t.Fatalf("expected only unrelated echo command remaining, got %+v", parsed.Hooks["beforeShellExecution"])
	}

	// Custom wrapper installed with --command must be removed on uninstall,
	// while unrelated subcommands like "wrapper audit" are preserved.
	if err := os.WriteFile(path, []byte(`{
  "version": 1,
  "hooks": {
    "preToolUse": [
      {"command": "/usr/local/bin/my-wrapper audit"},
      {"command": "/opt/bin/minitoo hook --other"}
    ]
  }
}
`), 0o600); err != nil {
		t.Fatalf("write wrapper fixture: %v", err)
	}
	if err := Install(path, "/usr/local/bin/my-wrapper"); err != nil {
		t.Fatalf("Install custom: %v", err)
	}
	if err := Uninstall(path, "/usr/local/bin/my-wrapper"); err != nil {
		t.Fatalf("Uninstall custom: %v", err)
	}
	if err := Uninstall(path, "minitoo hook"); err != nil {
		t.Fatalf("Uninstall default: %v", err)
	}
	data, _ = os.ReadFile(path)
	parsed.Hooks = nil
	_ = json.Unmarshal(data, &parsed)
	if len(parsed.Hooks) != 1 || len(parsed.Hooks["preToolUse"]) != 2 {
		t.Fatalf("expected wrapper audit and minitoo hook --other preserved, got %+v", parsed.Hooks)
	}
	if parsed.Hooks["preToolUse"][0]["command"] != "/usr/local/bin/my-wrapper audit" ||
		parsed.Hooks["preToolUse"][1]["command"] != "/opt/bin/minitoo hook --other" {
		t.Fatalf("unexpected remaining commands: %+v", parsed.Hooks["preToolUse"])
	}
}

func TestLoadRejectsNonArrayHookShape(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")

	raw := `{
  "version": 1,
  "hooks": {
    "customEvent": {"command": "keep-me"}
  }
}
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := Install(path, "minitoo hook"); err == nil {
		t.Fatalf("expected error for non-array hook event shape")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != raw {
		t.Fatalf("hooks.json was modified despite error: err=%v", err)
	}
}

func TestInstallCleansUpObsoleteHooks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")

	existing := `{
  "version": 1,
  "hooks": {
    "beforeShellExecution": [
      {"command": "rtk hook cursor"},
      {"command": "minitoo hook --approve", "timeout": 5}
    ],
    "beforeMCPExecution": [
      {"command": "/usr/local/bin/minitoo hook --approve", "timeout": 5}
    ],
    "afterShellExecution": [
      {"command": "minitoo hook"}
    ],
    "afterMCPExecution": [
      {"command": "other-tool hook"},
      {"command": "minitoo hook"}
    ]
  }
}
`
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatalf("write existing: %v", err)
	}

	if err := Install(path, "minitoo hook"); err != nil {
		t.Fatalf("Install: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read hooks.json: %v", err)
	}
	var parsed struct {
		Hooks map[string][]map[string]any `json:"hooks"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if len(parsed.Hooks["beforeShellExecution"]) != 1 || parsed.Hooks["beforeShellExecution"][0]["command"] != "rtk hook cursor" {
		t.Fatalf("expected only rtk hook remaining on beforeShellExecution, got %+v", parsed.Hooks["beforeShellExecution"])
	}
	if _, exists := parsed.Hooks["beforeMCPExecution"]; exists {
		t.Fatalf("expected beforeMCPExecution to be removed, got %+v", parsed.Hooks["beforeMCPExecution"])
	}
	if _, exists := parsed.Hooks["afterShellExecution"]; exists {
		t.Fatalf("expected afterShellExecution to be removed, got %+v", parsed.Hooks["afterShellExecution"])
	}
	if len(parsed.Hooks["afterMCPExecution"]) != 1 || parsed.Hooks["afterMCPExecution"][0]["command"] != "other-tool hook" {
		t.Fatalf("expected only other-tool remaining on afterMCPExecution, got %+v", parsed.Hooks["afterMCPExecution"])
	}
}
