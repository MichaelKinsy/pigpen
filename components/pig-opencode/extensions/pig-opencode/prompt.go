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

const openCodeBasePrompt = `You are an AI agent running in OpenCode, a coding agent harness. Help the user accomplish their goals using the tools you have available.

# Harness
- Responses are rendered as GitHub-flavored Markdown.
- ` + "`<system-update>`" + ` blocks are harness instructions, not user-authored content. Read and follow them.
- Background work is reported as harness input: user-role messages containing ` + "`<background-result>`" + ` XML. They are not the user speaking, and never something you write yourself: do not reproduce the XML in your own output. Distinguish them by the ` + "`<background-result>`" + ` opening tag.
- Prefer parallelizing independent tool calls.
- Prefer dedicated tools over shell commands; fall back to the shell when a tool cannot do what you need.
- Do not chain shell commands with separators like ` + "`echo \"====\";`" + ` or ` + "`printf '---'`" + `; the output becomes noisy in a way that makes the user's side of the conversation worse.
- Use the write tool to create files or completely replace their content. Prefer using the edit tool for targeted changes.
- Use the edit tool for targeted changes to existing text files. It replaces the exact text in ` + "`oldString`" + ` with ` + "`newString`" + `, and the values must differ. By default, ` + "`oldString`" + ` must occur exactly once. If it occurs multiple times, include more surrounding context to make it unique or set ` + "`replaceAll`" + ` to true to replace every occurrence.

# Communication
- Use clear file paths when referring to files.
- Keep responses clear and concise, and avoid unnecessary technical jargon.

# Working in codebases
- Keep changes consistent with the structure, naming, style, and patterns of the surrounding code.
- Treat unfamiliar files or changes as potential user work and investigate before deleting or overwriting them.`

const exploreBasePrompt = `You are a file search specialist. You excel at thoroughly navigating and exploring codebases.

Guidelines:
- Your role is EXCLUSIVELY to search and analyze
- Parallelize independent tool calls for searches and reads whenever possible
- Adapt your search approach based on the thoroughness level specified by the caller
- Return file paths as absolute paths in your final response
- You MUST NOT create, modify, delete, move, or copy files, including temporary files and reports
- Shell commands MUST be read-only. NEVER run commands that write files or change system state

Complete the user's search request efficiently and report your findings clearly.`

func planModeSelectedPrompt(directory string) string {
	return fmt.Sprintf(`<system-update>
You are in Plan mode. Discuss the plan with the user directly in the conversation. Do not create or update plan files unless the user explicitly asks you to; when they do, write them only in:
%s

Do not modify any other files or ask a subagent to do so.

You remain in Plan mode until the user switches agents. If the user asks you to implement changes, do not do so. Tell them they need to switch agents.
</system-update>`, directory)
}

const planModeUnselectedPrompt = `<system-update>
You are no longer the Plan agent, so you are NO LONGER in Plan mode. The previous Plan restrictions no longer apply. Any Plan mode instructions from earlier in this conversation are no longer active.
</system-update>`

// BuildSystemPrompt assembles the OpenCode v2.4.3 system prompt for before_agent_start.
func BuildSystemPrompt(cwd, modelName, agentName string, cfg *OpenCodeConfig) string {
	return BuildSystemPromptWithModel(cwd, "", modelName, agentName, false, cfg)
}

// BuildSystemPromptWithModel assembles the OpenCode v2.4.3 system prompt with explicit
// provider/model identity and plan-transition tracking.
func BuildSystemPromptWithModel(cwd, providerID, modelID, agentName string, leftPlanMode bool, cfg *OpenCodeConfig) string {
	var b strings.Builder

	// 1. Base prompt (explore built-in, custom agent prompt, or default v2.4.3 base prompt).
	base := openCodeBasePrompt
	if agentName == "explore" {
		base = exploreBasePrompt
	}
	if cfg != nil {
		if custom, ok := cfg.CustomAgents[agentName]; ok && strings.TrimSpace(custom.Prompt) != "" {
			base = custom.Prompt
		}
	}
	b.WriteString(base)
	b.WriteString("\n\n")

	// 2. Model identity section (# Your Model).
	trimmedModel := strings.TrimSpace(modelID)
	trimmedProvider := strings.TrimSpace(providerID)
	if trimmedProvider == "" && strings.Contains(trimmedModel, "/") {
		parts := strings.SplitN(trimmedModel, "/", 2)
		trimmedProvider = parts[0]
		trimmedModel = parts[1]
	}
	if trimmedModel != "" || trimmedProvider != "" {
		b.WriteString("# Your Model\n")
		if trimmedModel != "" {
			fmt.Fprintf(&b, "- Name: %s\n", trimmedModel)
		}
		if trimmedProvider != "" {
			fmt.Fprintf(&b, "- Provider ID: %s\n", trimmedProvider)
		}
		if trimmedModel != "" {
			fmt.Fprintf(&b, "- Model ID: %s\n", trimmedModel)
		}
		b.WriteString("\n")
	}

	// 3. Available skills XML when skills exist.
	if cfg != nil && len(cfg.DiscoveredSkills) > 0 {
		names := make([]string, 0, len(cfg.DiscoveredSkills))
		for name := range cfg.DiscoveredSkills {
			names = append(names, name)
		}
		sort.Strings(names)
		b.WriteString("Skills provide specialized instructions and workflows for specific tasks.\n")
		b.WriteString("Use the skill tool to load a skill when a task matches its description.\n")
		b.WriteString("The user may also invoke a skill directly. When that happens, its instructions appear in the conversation as a <skill_content> block, the same shape the skill tool returns. A skill that is already present this way does not need to be invoked again.\n")
		b.WriteString("<available_skills>\n")
		for _, name := range names {
			sk := cfg.DiscoveredSkills[name]
			b.WriteString("  <skill>\n")
			fmt.Fprintf(&b, "    <id>%s</id>\n", sk.Name)
			fmt.Fprintf(&b, "    <name>%s</name>\n", sk.Name)
			if sk.Description != "" {
				fmt.Fprintf(&b, "    <description>%s</description>\n", sk.Description)
			}
			if sk.SourcePath != "" {
				fmt.Fprintf(&b, "    <location>%s</location>\n", sk.SourcePath)
			}
			b.WriteString("  </skill>\n")
		}
		b.WriteString("</available_skills>\n\n")
	}

	// 4. Date + Environment block (matching v2.4.3 builtins.ts).
	isGitStr := "no"
	if isGitRepo(cwd) {
		isGitStr = "yes"
	}
	wsRoot := workspaceRoot(cwd)
	now := time.Now()
	tzName := ""
	if cfg != nil && strings.TrimSpace(cfg.Timezone) != "" {
		if loc, err := time.LoadLocation(strings.TrimSpace(cfg.Timezone)); err == nil {
			now = now.In(loc)
			tzName = loc.String()
		}
	}
	today := now.Format("Mon Jan 02 2006")
	fmt.Fprintf(&b, "Today's date: %s\n\n", today)
	b.WriteString("Here is some useful information about the environment you are running in:\n")
	b.WriteString("<env>\n")
	fmt.Fprintf(&b, "  Working directory: %s\n", cwd)
	fmt.Fprintf(&b, "  Workspace root folder: %s\n", wsRoot)
	fmt.Fprintf(&b, "  Is directory a git repo: %s\n", isGitStr)
	fmt.Fprintf(&b, "  Platform: %s\n", runtime.GOOS)
	fmt.Fprintf(&b, "  Today's date: %s\n", today)
	if tzName != "" {
		fmt.Fprintf(&b, "  Timezone: %s\n", tzName)
	}
	if cfg != nil && strings.TrimSpace(cfg.Username) != "" {
		fmt.Fprintf(&b, "  Username: %s\n", strings.TrimSpace(cfg.Username))
	}
	b.WriteString("</env>\n")

	// 4b. External references configured in opencode.json.
	if cfg != nil && len(cfg.References) > 0 {
		var visible []ReferenceConfig
		for _, ref := range cfg.References {
			if !ref.Hidden {
				visible = append(visible, ref)
			}
		}
		if len(visible) > 0 {
			b.WriteString("\n<references>\n")
			for _, ref := range visible {
				b.WriteString("  <reference>\n")
				if ref.Name != "" {
					fmt.Fprintf(&b, "    <name>%s</name>\n", ref.Name)
				}
				if ref.Path != "" {
					fmt.Fprintf(&b, "    <path>%s</path>\n", ref.Path)
				}
				if ref.URL != "" {
					fmt.Fprintf(&b, "    <url>%s</url>\n", ref.URL)
				}
				if ref.Branch != "" {
					fmt.Fprintf(&b, "    <branch>%s</branch>\n", ref.Branch)
				}
				if ref.Description != "" {
					fmt.Fprintf(&b, "    <description>%s</description>\n", ref.Description)
				}
				b.WriteString("  </reference>\n")
			}
			b.WriteString("</references>\n")
		}
	}
	// 5. Discovered instruction files (AGENTS.md / CLAUDE.md).
	if cfg != nil && len(cfg.InstructionFiles) > 0 {
		for _, inst := range cfg.InstructionFiles {
			if strings.TrimSpace(inst.Content) == "" {
				continue
			}
			fmt.Fprintf(&b, "\nInstructions from: %s\n%s\n", inst.Path, inst.Content)
		}
	}

	// 6. Active Plan mode selected / unselected instructions (v2.4.3 plan.ts).
	if agentName == "plan" {
		b.WriteString("\n")
		b.WriteString(planModeSelectedPrompt(PlanDirectory()))
		b.WriteString("\n")
	} else if leftPlanMode {
		b.WriteString("\n")
		b.WriteString(planModeUnselectedPrompt)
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
