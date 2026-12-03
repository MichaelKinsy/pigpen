package guardrails

// Built-in defaults (src/shared/config/defaults.ts), verbatim: these are the
// rules users see and the patterns the permission gate ships with, so a change
// here is a change in behaviour, not a port detail.

// defaultConfig is the resolved config before any scope is merged in. It is
// rebuilt on every merge because the merge mutates it.
func defaultConfig() map[string]any {
	return map[string]any{
		"version":              PackageVersion,
		"enabled":              true,
		"applyBuiltinDefaults": true,
		"features": map[string]any{
			"policies":        true,
			"permissionGate":  true,
			"pathAccess":      false,
		},
		"delegation": map[string]any{"timeoutMs": 10000},
		"prompts":    map[string]any{"inputGuardMs": 1000},
		"pathAccess": map[string]any{
			"mode":         "ask",
			"applyTo":      "all",
			"allowedPaths": []any{map[string]any{"kind": KindFile, "path": "/dev/null"}},
			"alwaysScope":  "local",
		},
		"policies": map[string]any{"rules": builtinPolicyRules()},
		"permissionGate": map[string]any{
			"patterns":            builtinPermissionGatePatterns(),
			"useBuiltinMatchers":  true,
			"requireConfirmation": true,
			"allowedPatterns":     []any{},
			"autoDenyPatterns":    []any{},
		},
	}
}

func builtinPolicyRules() []any {
	return []any{
		map[string]any{
			"id":          "secret-files",
			"description": "Files containing secrets",
			"patterns": []any{
				map[string]any{"pattern": ".env"},
				map[string]any{"pattern": ".env.local"},
				map[string]any{"pattern": ".env.production"},
				map[string]any{"pattern": ".env.prod"},
				map[string]any{"pattern": ".dev.vars"},
			},
			"allowedPatterns": []any{
				map[string]any{"pattern": "*.example.env"},
				map[string]any{"pattern": "*.sample.env"},
				map[string]any{"pattern": "*.test.env"},
				map[string]any{"pattern": ".env.example"},
				map[string]any{"pattern": ".env.sample"},
				map[string]any{"pattern": ".env.test"},
			},
			"protection":  "noAccess",
			"onlyIfExists": true,
			"blockMessage": "Accessing {file} is not allowed. This file contains secrets. " +
				"Explain to the user why you want to access this file, and if changes are needed ask the user to make them.",
		},
		map[string]any{
			"id":          "home-ssh",
			"description": "SSH directory and keys",
			"enabled":     false,
			"patterns": []any{
				map[string]any{"pattern": "~/.ssh/**"},
				map[string]any{"pattern": "~/.ssh/*_rsa"},
				map[string]any{"pattern": "~/.ssh/*_ed25519"},
				map[string]any{"pattern": "~/.ssh/*.pem"},
			},
			"allowedPatterns": []any{map[string]any{"pattern": "~/.ssh/*.pub"}},
			"protection":      "noAccess",
			"onlyIfExists":    true,
			"blockMessage": "Accessing {file} is not allowed. This file is part of your SSH configuration " +
				"and may contain private keys or sensitive host information.",
		},
		map[string]any{
			"id":          "home-config",
			"description": "Sensitive user configuration directories",
			"enabled":     false,
			"patterns": []any{
				map[string]any{"pattern": "~/.config/gh/**"},
				map[string]any{"pattern": "~/.config/gcloud/**"},
				map[string]any{"pattern": "~/.config/op/**"},
				map[string]any{"pattern": "~/.config/sops/**"},
			},
			"protection":   "noAccess",
			"onlyIfExists": true,
			"blockMessage": "Accessing {file} is not allowed. This file is in a sensitive user configuration " +
				"directory and may contain credentials or tokens.",
		},
		map[string]any{
			"id":          "home-gpg",
			"description": "GPG keys and configuration",
			"enabled":     false,
			"patterns": []any{
				map[string]any{"pattern": "~/.gnupg/**"},
				map[string]any{"pattern": "~/*.gpg"},
				map[string]any{"pattern": "~/.gpg-agent.conf"},
			},
			"protection":   "noAccess",
			"onlyIfExists": true,
			"blockMessage": "Accessing {file} is not allowed. This file is part of your GPG configuration " +
				"and may contain private keys or trust settings.",
		},
	}
}

func builtinPermissionGatePatterns() []any {
	entries := []struct{ pattern, description string }{
		{"rm -rf", "recursive force delete"},
		{"sudo", "superuser command"},
		{"dd of=", "disk write operation"},
		{"mkfs.", "filesystem format"},
		{"chmod -R 777", "insecure recursive permissions"},
		{"chown -R", "recursive ownership change"},
		{"doas", "privileged command execution"},
		{"pkexec", "privileged command execution"},
		{"shred", "secure file overwrite"},
		{"wipefs", "filesystem signature wipe"},
		{"blkdiscard", "block device discard"},
		{"fdisk", "disk partitioning"},
		{"parted", "disk partitioning"},
		{"docker run --privileged", "container with privileged mode"},
	}
	out := make([]any, len(entries))
	for i, entry := range entries {
		out[i] = map[string]any{"pattern": entry.pattern, "description": entry.description}
	}
	return out
}
