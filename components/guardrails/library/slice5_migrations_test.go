package guardrails

import (
	"encoding/json"
	"testing"
)

const (
	m005File = "src/shared/config/migration/005-normalize-allowed-paths"
	m010File = "src/shared/config/migration/010-allowed-paths-objects"
)

func configFromJSON(t *testing.T, raw string) Config {
	t.Helper()
	var c Config
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatalf("bad config json: %v", err)
	}
	return c
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func allowedPathsOf(t *testing.T, c Config) any {
	t.Helper()
	pathAccess, ok := c["pathAccess"].(map[string]any)
	if !ok {
		t.Fatalf("no pathAccess object in %s", jsonOf(t, c))
	}
	return pathAccess["allowedPaths"]
}

func TestMigration005(t *testing.T) {
	tw(t, m005File, "runs when any entry is a legacy pattern object", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":["/tmp/foo",{"pattern":"/tmp/bar"}]}}`)
		if !normalizeAllowedPathsShouldRun(c) {
			t.Fatal("shouldRun = false, want true")
		}
	})

	tw(t, m005File, "does not run when entries are already allowed path objects", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":[{"kind":"file","path":"/dev/null"},{"kind":"directory","path":"/tmp"}]}}`)
		if normalizeAllowedPathsShouldRun(c) {
			t.Fatal("shouldRun = true, want false")
		}
	})

	tw(t, m005File, "does not run for malformed objects without patterns", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":[{"kind":"file"},{"path":123}]}}`)
		if normalizeAllowedPathsShouldRun(c) {
			t.Fatal("shouldRun = true, want false")
		}
	})

	tw(t, m005File, "preserves strings, legacy patterns, and current path objects", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":[" /tmp/a ",{"pattern":"/tmp/b"},{"kind":"file","path":"/dev/null"}]}}`)
		got := jsonOf(t, allowedPathsOf(t, normalizeAllowedPathsRun(c, "")))
		want := `["/tmp/a","/tmp/b","/dev/null"]`
		if got != want {
			t.Fatalf("allowedPaths = %s, want %s", got, want)
		}
	})
}

func TestMigration010(t *testing.T) {
	tw(t, m010File, "runs when any entry is a legacy string", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":["/tmp/foo",{"kind":"file","path":"/a"}]}}`)
		if !allowedPathsObjectsShouldRun(c) {
			t.Fatal("shouldRun = false, want true")
		}
	})

	tw(t, m010File, "runs when all entries are legacy strings", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":["/tmp/","/dev/null"]}}`)
		if !allowedPathsObjectsShouldRun(c) {
			t.Fatal("shouldRun = false, want true")
		}
	})

	tw(t, m010File, "does not run when all entries are already objects", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":[{"kind":"file","path":"/dev/null"},{"kind":"directory","path":"/tmp"}]}}`)
		if allowedPathsObjectsShouldRun(c) {
			t.Fatal("shouldRun = true, want false")
		}
	})

	tw(t, m010File, "does not run when allowedPaths is absent", func(t *testing.T) {
		if allowedPathsObjectsShouldRun(Config{}) {
			t.Fatal("shouldRun = true, want false")
		}
	})

	tw(t, m010File, "does not run when allowedPaths is not an array", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":"nope"}}`)
		if allowedPathsObjectsShouldRun(c) {
			t.Fatal("shouldRun = true, want false")
		}
	})

	tw(t, m010File, "converts trailing-slash strings to directory grants", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":["/tmp/logs/"]}}`)
		got := jsonOf(t, allowedPathsOf(t, allowedPathsObjectsRun(c, "")))
		want := `[{"kind":"directory","path":"/tmp/logs"}]`
		if got != want {
			t.Fatalf("allowedPaths = %s, want %s", got, want)
		}
	})

	tw(t, m010File, "converts non-slash strings to file grants", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":["/dev/null","/etc/hosts"]}}`)
		got := jsonOf(t, allowedPathsOf(t, allowedPathsObjectsRun(c, "")))
		want := `[{"kind":"file","path":"/dev/null"},{"kind":"file","path":"/etc/hosts"}]`
		if got != want {
			t.Fatalf("allowedPaths = %s, want %s", got, want)
		}
	})

	tw(t, m010File, "passes through valid objects, stripping stray trailing slashes on directories", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":[{"kind":"file","path":"/a"},{"kind":"directory","path":"/tmp/logs/"}]}}`)
		got := jsonOf(t, allowedPathsOf(t, allowedPathsObjectsRun(c, "")))
		want := `[{"kind":"file","path":"/a"},{"kind":"directory","path":"/tmp/logs"}]`
		if got != want {
			t.Fatalf("allowedPaths = %s, want %s", got, want)
		}
	})

	tw(t, m010File, "drops entries with empty or invalid shapes", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":["   ",{"kind":"file"},{"kind":"x","path":"/y"}]}}`)
		got := jsonOf(t, allowedPathsOf(t, allowedPathsObjectsRun(c, "")))
		if got != `[]` {
			t.Fatalf("allowedPaths = %s, want []", got)
		}
	})

	tw(t, m010File, "does not stamp the version itself (the loader handles stamping)", func(t *testing.T) {
		c := configFromJSON(t, `{"pathAccess":{"allowedPaths":["/dev/null"]}}`)
		if _, ok := allowedPathsObjectsRun(c, "")["version"]; ok {
			t.Fatal("run stamped a version, want none")
		}
	})

	tw(t, m010File, "leaves the rest of the config intact", func(t *testing.T) {
		c := configFromJSON(t, `{"enabled":true,"features":{"pathAccess":true},"pathAccess":{"mode":"ask","allowedPaths":["/tmp/"]}}`)
		got := allowedPathsObjectsRun(c, "")
		if got["enabled"] != true {
			t.Fatalf("enabled = %v, want true", got["enabled"])
		}
		if features, _ := got["features"].(map[string]any); features["pathAccess"] != true {
			t.Fatalf("features.pathAccess = %v, want true", features["pathAccess"])
		}
		if pathAccess, _ := got["pathAccess"].(map[string]any); pathAccess["mode"] != "ask" {
			t.Fatalf("pathAccess.mode = %v, want ask", pathAccess["mode"])
		}
	})
}
