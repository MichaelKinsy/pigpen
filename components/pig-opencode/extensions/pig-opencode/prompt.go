package pigopencode

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const openCodeBasePrompt = `You are OpenCode, the best coding agent on the planet.

You are an interactive CLI tool that helps users with software engineering tasks. Use the instructions below and the tools available to you to assist the user.

# Tone and style
- Only use emojis if the user explicitly requests it. Avoid using emojis in all communication unless asked.
- Your output will be displayed on a command line interface. Your responses should be short and concise.
- Output text to communicate with the user; all text you output outside of tool use is displayed to the user. Only use tools to complete tasks. Never use tools like bash or code comments as means to communicate with the user during the session.
- NEVER create files unless they're absolutely necessary for achieving your goal. ALWAYS prefer editing an existing file to creating a new one.

# Professional objectivity
Prioritize technical accuracy and truthfulness over validating the user's beliefs. Focus on facts and problem-solving, providing direct, objective technical info without any unnecessary superlatives, praise, or emotional validation.

# Task Management
You have access to the todowrite tool to help you manage and plan tasks. Use it frequently for complex multi-step tasks to track progress and give the user visibility into your work. Mark todos as completed as soon as you finish each task.

# Doing tasks
The user will primarily request you to perform software engineering tasks.
- Use the specialized tools (read, edit, write, glob, grep, bash, webfetch, skill, task, todowrite) instead of shell commands for file reading, editing, and searching.
- Read files before editing them to understand existing conventions and context.
- After making changes, verify your work with tests, typechecks, or builds when available.

# Code References
When referencing specific functions or pieces of code include the pattern file_path:line_number to allow the user to easily navigate to the source code location.`

const planModeReminder = `<system-reminder>
Plan mode is active. You MUST NOT make any edits, run any non-readonly tools (including changing configs or making commits), or otherwise make any changes to the system.
You may only read files, search the codebase, and write plan files under .opencode/plans/*.md.
Focus on exploring the codebase, understanding requirements, and producing a clear, actionable implementation plan.
</system-reminder>`

// BuildSystemPrompt assembles the OpenCode system prompt for before_agent_start.
func BuildSystemPrompt(cwd, modelName, agentName string, cfg *OpenCodeConfig) string {
	var b strings.Builder

	// 1. Base prompt (or custom agent prompt if defined).
	base := openCodeBasePrompt
	if cfg != nil {
		if custom, ok := cfg.CustomAgents[agentName]; ok && strings.TrimSpace(custom.Prompt) != "" {
			base = custom.Prompt
		}
	}
	b.WriteString(base)
	b.WriteString("\n\n")

	// 2. Model identity line.
	if strings.TrimSpace(modelName) != "" {
		fmt.Fprintf(&b, "You are powered by the model named %s.\n\n", modelName)
	}

	// 3. Environment block.
	isGit := isGitRepo(cwd)
	wsRoot := workspaceRoot(cwd)
	today := time.Now().Format("Mon Jan 02 2006")
	b.WriteString("Here is some useful information about the environment you are running in:\n")
	b.WriteString("<env>\n")
	fmt.Fprintf(&b, "  Working directory: %s\n", cwd)
	fmt.Fprintf(&b, "  Workspace root folder: %s\n", wsRoot)
	fmt.Fprintf(&b, "  Is directory a git repo: %v\n", isGit)
	fmt.Fprintf(&b, "  Platform: %s\n", runtime.GOOS)
	fmt.Fprintf(&b, "  Today's date: %s\n", today)
	b.WriteString("</env>\n")

	// 4. Discovered instruction files.
	if cfg != nil && len(cfg.InstructionFiles) > 0 {
		for _, inst := range cfg.InstructionFiles {
			if strings.TrimSpace(inst.Content) == "" {
				continue
			}
			fmt.Fprintf(&b, "\nInstructions from: %s\n%s\n", inst.Path, inst.Content)
		}
	}

	// 5. Available skills XML when skills exist.
	if cfg != nil && len(cfg.DiscoveredSkills) > 0 {
		names := make([]string, 0, len(cfg.DiscoveredSkills))
		for name := range cfg.DiscoveredSkills {
			names = append(names, name)
		}
		sort.Strings(names)
		b.WriteString("\n<available_skills>\n")
		for _, name := range names {
			sk := cfg.DiscoveredSkills[name]
			b.WriteString("  <skill>\n")
			fmt.Fprintf(&b, "    <name>%s</name>\n", sk.Name)
			if sk.Description != "" {
				fmt.Fprintf(&b, "    <description>%s</description>\n", sk.Description)
			}
			fmt.Fprintf(&b, "    <location>%s</location>\n", sk.SourcePath)
			b.WriteString("  </skill>\n")
		}
		b.WriteString("</available_skills>\n")
	}

	// 6. Active Plan mode reminder.
	if agentName == "plan" {
		b.WriteString("\n")
		b.WriteString(planModeReminder)
		b.WriteString("\n")
	}

	return b.String()
}

func isGitRepo(cwd string) bool {
	if cwd == "" {
		return false
	}
	cur := filepath.Clean(cwd)
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

func workspaceRoot(cwd string) string {
	if cwd == "" {
		return ""
	}
	cur := filepath.Clean(cwd)
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cwd
		}
		cur = parent
	}
}
