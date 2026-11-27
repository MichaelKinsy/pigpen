package guardrails

import (
	"path/filepath"
	"strings"
	"testing"
)

const grTrustedConfigFile = "tests/trusted-project-config"

// fakeCommandUI answers the commands' dialogs from a queue of picks, recording
// every notification.
type fakeCommandUI struct {
	answers []string
	calls   int
	notices []string
}

func (f *fakeCommandUI) HasUI() bool { return true }

func (f *fakeCommandUI) Select(_ string, options []string) (string, bool, error) {
	if f.calls >= len(f.answers) {
		return "", false, nil
	}
	answer := f.answers[f.calls]
	f.calls++
	for _, option := range options {
		if option == answer {
			return answer, true, nil
		}
	}
	// A prefix match, so a label carrying a description still resolves.
	for _, option := range options {
		if strings.HasPrefix(option, answer) {
			return option, true, nil
		}
	}
	return "", false, nil
}

func (f *fakeCommandUI) Notify(message, _ string) { f.notices = append(f.notices, message) }

// configLoaderFor points a loader at a temporary agent dir and cwd.
func configLoaderFor(t *testing.T) (*ConfigLoader, string) {
	t.Helper()
	agent := fromSlash(t.TempDir())
	cwd := fromSlash(t.TempDir())
	t.Setenv("PIG_CODING_AGENT_DIR", agent)
	return NewConfigLoader(), cwd
}

func TestTrustedProjectConfig(t *testing.T) {
	tw(t, grTrustedConfigFile, "preserves trusted project settings and session grants after onboarding", func(t *testing.T) {
		loader, cwd := configLoaderFor(t)
		localPath := filepath.Join(cwd, ".pig", "extensions", "guardrails.json")
		writeConfigFile(t, localPath, `{"enabled":false}`)

		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := loader.LoadProject(cwd, func() bool { return true }); err != nil {
			t.Fatalf("load project: %v", err)
		}
		if err := loader.Save("memory", Config{"pathAccess": map[string]any{"mode": "block"}}); err != nil {
			t.Fatalf("save memory: %v", err)
		}

		ui := &fakeCommandUI{answers: []string{
			"Continue",
			onboardingDefaultsRecommended,
			onboardingPathAsk,
			"Apply",
		}}
		if err := RunOnboarding(loader, ui); err != nil {
			t.Fatalf("onboarding: %v", err)
		}

		if got := loader.ProjectState(); got != "trusted" {
			t.Fatalf("project state = %q", got)
		}
		// The trusted project's own file still wins over the onboarded global.
		if loader.Config().Enabled {
			t.Fatalf("enabled = true, want the project's false")
		}
		// The session grant still wins over the onboarded global's ask mode.
		if got := loader.Config().PathAccess.Mode; got != "block" {
			t.Fatalf("pathAccess.mode = %q, want block", got)
		}
		global := loader.RawConfig("global")
		onboarding, _ := global["onboarding"].(map[string]any)
		if completed, _ := onboarding["completed"].(bool); !completed {
			t.Fatalf("global onboarding.completed = %#v", onboarding["completed"])
		}
	})

	tw(t, grTrustedConfigFile, "blocks editing on the Local settings tab in an untrusted project", func(t *testing.T) {
		loader, cwd := configLoaderFor(t)
		localPath := filepath.Join(cwd, ".pig", "extensions", "guardrails.json")
		writeConfigFile(t, localPath, `{"enabled":true}`)
		before := readConfigFile(t, localPath)

		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := loader.LoadProject(cwd, func() bool { return false }); err != nil {
			t.Fatalf("load project: %v", err)
		}

		ui := &fakeCommandUI{}
		if err := RunSettings(loader, ui); err != nil {
			t.Fatalf("settings: %v", err)
		}

		// The notice replaces the Local tab's fields, so nothing is asked and
		// nothing is saved.
		if ui.calls != 0 {
			t.Fatalf("settings asked %d dialogs, want 0", ui.calls)
		}
		notice := strings.Join(ui.notices, "\n")
		for _, want := range []string{
			"Project not trusted",
			"Settings in " + localPath + " are ignored.",
			"Use /trust and restart Pi to apply them.",
		} {
			if !strings.Contains(notice, want) {
				t.Fatalf("notice = %q, want %q", notice, want)
			}
		}
		if after := readConfigFile(t, localPath); after != before {
			t.Fatalf("local config changed:\n%s", after)
		}
	})
}
