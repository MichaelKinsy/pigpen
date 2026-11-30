package pigopencode

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

// OpenCodeThemes lists the built-in OpenCode TUI themes.
var OpenCodeThemes = []string{
	"opencode",
	"catppuccin",
	"dracula",
	"gruvbox",
	"tokyonight",
	"nord",
	"onedark",
	"monokai",
	"solarized",
	"github",
	"rosepine",
	"kanagawa",
	"everforest",
	"ayu",
	"vesper",
}

func (s *runtimeState) registerCommands(ext *sdk.Extension) {
	ext.Command("agent", "Switch active OpenCode agent (build, plan, or custom primary agent)", func(ctx sdk.Context, args string) error {
		target := strings.TrimSpace(args)
		primary := s.primaryAgentNames()
		if target == "" {
			if ctx.HasUI() {
				choice, ok, err := ctx.Select("Select OpenCode agent", primary)
				if err != nil {
					return err
				}
				if !ok {
					return nil
				}
				if str, ok := choice.(string); ok {
					target = str
				}
			} else {
				ctx.Notify(fmt.Sprintf("Active agent: %s (available: %s)", s.getAgent(), strings.Join(primary, ", ")), "info")
				return nil
			}
		}
		if target == "" {
			return nil
		}
		if !s.isKnownAgent(target) {
			ctx.Notify(fmt.Sprintf("Unknown agent %q. Available: %s", target, strings.Join(primary, ", ")), "warning")
			return nil
		}
		s.setAgent(ctx, target)
		ctx.Notify(fmt.Sprintf("Switched agent to %s", target), "info")
		return nil
	})

	ext.Command("build", "Switch to build mode (default agent)", func(ctx sdk.Context, _ string) error {
		s.setAgent(ctx, "build")
		ctx.Notify("Switched to build mode", "info")
		return nil
	})

	ext.Command("plan", "Switch to plan mode (read-only)", func(ctx sdk.Context, _ string) error {
		s.setAgent(ctx, "plan")
		ctx.Notify("Switched to plan mode (read-only)", "info")
		return nil
	})

	ext.Command("themes", "Switch OpenCode theme", func(ctx sdk.Context, args string) error {
		target := strings.TrimSpace(args)
		if target == "" {
			if ctx.HasUI() {
				choice, ok, err := ctx.Select("Select OpenCode theme", OpenCodeThemes)
				if err != nil {
					return err
				}
				if !ok {
					return nil
				}
				if str, ok := choice.(string); ok {
					target = str
				}
			} else {
				ctx.Notify(fmt.Sprintf("Active theme: %s (available: %s)", s.getTheme(), strings.Join(OpenCodeThemes, ", ")), "info")
				return nil
			}
		}
		if target == "" {
			return nil
		}
		s.setTheme(ctx, target)
		ctx.Notify(fmt.Sprintf("Switched theme to %s", target), "info")
		return nil
	})

	ext.Command("status", "Show OpenCode status (agent, model, config, skills, MCP, modified files)", func(ctx sdk.Context, _ string) error {
		cfg := s.getConfig()
		modified := s.getModifiedFiles()
		todos := s.getTodos()

		var b strings.Builder
		fmt.Fprintf(&b, "OpenCode Status\n")
		fmt.Fprintf(&b, "  Agent:    %s\n", s.getAgent())
		fmt.Fprintf(&b, "  Theme:    %s\n", s.getTheme())
		fmt.Fprintf(&b, "  Model:    %s\n", ctx.ModelQualified())
		fmt.Fprintf(&b, "  Configs:  %d loaded\n", len(cfg.LoadedFiles))
		for _, f := range cfg.LoadedFiles {
			fmt.Fprintf(&b, "    - %s\n", f)
		}
		fmt.Fprintf(&b, "  Skills:   %d discovered\n", len(cfg.DiscoveredSkills))
		fmt.Fprintf(&b, "  MCP:      %d configured\n", len(cfg.MCP))
		fmt.Fprintf(&b, "  Todos:    %d\n", len(todos))
		fmt.Fprintf(&b, "  Modified: %d file(s)\n", len(modified))
		if len(cfg.Warnings) > 0 {
			fmt.Fprintf(&b, "  Warnings: %d\n", len(cfg.Warnings))
			for _, w := range cfg.Warnings {
				fmt.Fprintf(&b, "    ! %s\n", w)
			}
		}
		ctx.Notify(strings.TrimRight(b.String(), "\n"), "info")
		return nil
	})

	ext.Command("sessions", "List or switch sessions", func(ctx sdk.Context, _ string) error {
		ctx.Notify(fmt.Sprintf("Current session: %s (use /new or /resume to manage sessions)", ctx.SessionName()), "info")
		return nil
	})

	ext.Command("init", "Generate an AGENTS.md file for this repository", func(ctx sdk.Context, _ string) error {
		prompt := "Analyze this repository and create a concise, accurate AGENTS.md at the workspace root documenting the project structure, build/test commands, architecture, and coding conventions."
		return ctx.SendUserMessage(prompt, "")
	})

	ext.Command("review", "Review recent changes in the repository", func(ctx sdk.Context, args string) error {
		target := strings.TrimSpace(args)
		prompt := "Review the current uncommitted git diff for bugs, regressions, security issues, and maintainability. Provide concrete file_path:line_number findings."
		if target != "" {
			prompt = fmt.Sprintf("Review %s for bugs, regressions, security issues, and maintainability. Provide concrete file_path:line_number findings.", target)
		}
		return ctx.SendUserMessage(prompt, "")
	})

	ext.Command("undo", "Undo the last conversation turn", func(ctx sdk.Context, _ string) error {
		ctx.Notify("Undo requested — use session tree navigation to revert to an earlier turn.", "info")
		return nil
	})

	ext.Command("redo", "Redo the last undone turn", func(ctx sdk.Context, _ string) error {
		ctx.Notify("Redo requested — use session tree navigation to restore a branch.", "info")
		return nil
	})

	ext.Command("copy", "Copy the last assistant response", func(ctx sdk.Context, _ string) error {
		ctx.Notify("Use terminal selection or /export to copy conversation output.", "info")
		return nil
	})

	ext.Command("export", "Export the current session summary", func(ctx sdk.Context, _ string) error {
		ctx.Notify(fmt.Sprintf("Session %q active (agent=%s, modified=%d)", ctx.SessionName(), s.getAgent(), len(s.getModifiedFiles())), "info")
		return nil
	})

	ext.Command("diff", "Show git diff of modified files", func(ctx sdk.Context, _ string) error {
		cwd := s.effectiveCwd(ctx)
		cmd := exec.Command("git", "diff", "--stat")
		cmd.Dir = cwd
		out, err := cmd.CombinedOutput()
		if err != nil {
			ctx.Notify(fmt.Sprintf("git diff failed: %v", err), "warning")
			return nil
		}
		text := strings.TrimSpace(string(out))
		if text == "" {
			text = "No uncommitted changes."
		}
		ctx.Notify(text, "info")
		return nil
	})

	ext.Command("skills", "List discovered OpenCode skills", func(ctx sdk.Context, _ string) error {
		cfg := s.getConfig()
		if len(cfg.DiscoveredSkills) == 0 {
			ctx.Notify("No skills discovered.", "info")
			return nil
		}
		names := make([]string, 0, len(cfg.DiscoveredSkills))
		for k := range cfg.DiscoveredSkills {
			names = append(names, k)
		}
		sort.Strings(names)
		var b strings.Builder
		b.WriteString("Discovered skills:\n")
		for _, name := range names {
			sk := cfg.DiscoveredSkills[name]
			if sk.Description != "" {
				fmt.Fprintf(&b, "  - %s: %s\n", sk.Name, sk.Description)
			} else {
				fmt.Fprintf(&b, "  - %s\n", sk.Name)
			}
		}
		ctx.Notify(strings.TrimRight(b.String(), "\n"), "info")
		return nil
	})

	ext.Command("help", "Show OpenCode slash commands", func(ctx sdk.Context, _ string) error {
		help := strings.Join([]string{
			"OpenCode commands:",
			"  /agent [name]  Switch agent (build, plan, custom)",
			"  /build         Switch to build mode",
			"  /plan          Switch to plan mode (read-only)",
			"  /themes [name] Switch OpenCode theme",
			"  /status        Show agent, model, config, skills, MCP, modified files",
			"  /skills        List discovered skills",
			"  /diff          Show git diff summary",
			"  /init          Generate AGENTS.md for this repo",
			"  /review [ref]  Review recent changes",
			"  /details       Toggle tool output expansion",
			"  /thinking      Toggle thinking visibility",
			"  /sessions      Show session info",
			"  /undo /redo /copy /export /exit /q",
		}, "\n")
		ctx.Notify(help, "info")
		return nil
	})

	ext.Command("details", "Toggle tool output details expansion", func(ctx sdk.Context, _ string) error {
		expanded, err := ctx.GetToolsExpanded()
		if err != nil {
			ctx.Notify(fmt.Sprintf("Failed to toggle details: %v", err), "warning")
			return nil
		}
		ctx.SetToolsExpanded(!expanded)
		if !expanded {
			ctx.Notify("Tool details expanded", "info")
		} else {
			ctx.Notify("Tool details collapsed", "info")
		}
		return nil
	})

	ext.Command("thinking", "Toggle thinking display", func(ctx sdk.Context, _ string) error {
		ctx.Notify("Use Ctrl+T or PiG thinking toggle to show/hide thinking blocks.", "info")
		return nil
	})

	ext.Command("exit", "Exit OpenCode", func(ctx sdk.Context, _ string) error {
		ctx.Shutdown()
		return nil
	})

	ext.Command("q", "Exit OpenCode", func(ctx sdk.Context, _ string) error {
		ctx.Shutdown()
		return nil
	})
}

func (s *runtimeState) registerCustomCommands(ext *sdk.Extension, cfg *OpenCodeConfig) {
	if cfg == nil || len(cfg.CustomCommands) == 0 {
		return
	}
	names := make([]string, 0, len(cfg.CustomCommands))
	for k := range cfg.CustomCommands {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		cmdDef := cfg.CustomCommands[name]
		desc := cmdDef.Description
		if desc == "" {
			desc = fmt.Sprintf("Custom command from %s", cmdDef.SourcePath)
		}
		ext.Command(cmdDef.Name, desc, func(ctx sdk.Context, args string) error {
			rendered := expandCommandTemplate(cmdDef.Template, args)
			if cmdDef.Agent != "" && s.isKnownAgent(cmdDef.Agent) {
				s.setAgent(ctx, cmdDef.Agent)
			}
			return ctx.SendUserMessage(rendered, "")
		})
	}
}

func expandCommandTemplate(tmpl, args string) string {
	out := strings.ReplaceAll(tmpl, "$ARGUMENTS", args)
	fields := strings.Fields(args)
	for i, f := range fields {
		out = strings.ReplaceAll(out, fmt.Sprintf("$%d", i+1), f)
	}
	return out
}
