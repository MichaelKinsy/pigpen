// Package extract deterministically parses upstream TypeScript, JavaScript,
// Python, and theme JSON files from Pi extensions and agent repositories into
// a schema-valid portmap.SurfaceInventory (inventory.json) and can bootstrap a
// portmap.PortMap skeleton.
package extract

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/portmap"
)

// Options configures upstream surface extraction.
type Options struct {
	SrcDir      string
	Name        string
	Version     string
	RepoURL     string
	Commit      string
	IncludeDirs []string
	ExcludeDirs []string
}

var defaultSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"dist":         true,
	"build":        true,
	"coverage":     true,
	"__tests__":    true,
	"__pycache__":  true,
	"test":         true,
	"tests":        true,
	"fixtures":     true,
	".venv":        true,
	"vendor":       true,
}

var (
	// TS/JS Pi SDK registration call patterns (RE2-compatible: no backreferences).
	reRegisterToolObj  = regexp.MustCompile(`\b(?:[A-Za-z_$][\w$]*\.)?registerTool\s*\(\s*\{`)
	reRegisterToolCall = regexp.MustCompile(`\b(?:[A-Za-z_$][\w$]*\.)?registerTool\s*\(\s*`)
	rePiToolCall       = regexp.MustCompile(`\b(?:pi\.)?tool\s*\(\s*`)
	reRegisterCmdObj   = regexp.MustCompile(`\b(?:[A-Za-z_$][\w$]*\.)?registerCommand\s*\(\s*\{`)
	reRegisterCmdCall  = regexp.MustCompile(`\b(?:[A-Za-z_$][\w$]*\.)?registerCommand\s*\(\s*`)
	reRegisterShortObj = regexp.MustCompile(`\b(?:[A-Za-z_$][\w$]*\.)?registerShortcut\s*\(\s*\{`)
	reRegisterShortCal = regexp.MustCompile(`\b(?:[A-Za-z_$][\w$]*\.)?registerShortcut\s*\(\s*`)
	rePiOnEventCall    = regexp.MustCompile(`\bpi(?:\.events)?\.on\s*\(\s*`)
	reRegisterFlagObj  = regexp.MustCompile(`\b(?:[A-Za-z_$][\w$]*\.)?registerFlag\s*\(\s*\{`)
	reRegisterFlagCall = regexp.MustCompile(`\b(?:[A-Za-z_$][\w$]*\.)?registerFlag\s*\(\s*`)

	// Config & preset patterns.
	reDefaultConfigDecl = regexp.MustCompile(`\bexport\s+(?:const|let|var)\s+(?:DEFAULT_CONFIG|defaultConfig)\b[^={]*=\s*\{`)
	rePresetConst       = regexp.MustCompile(`\b(?:export\s+)?(?:const|let|var)\s+(PRESET_[A-Za-z0-9_]+)\b`)
	rePresetsObject     = regexp.MustCompile(`\b(?:export\s+)?(?:const|let|var)\s+(?:PRESETS|presets|CONFIG_PRESETS|configPresets)\b[^={]*=\s*\{`)

	// UI surface patterns.
	reSetFooter      = regexp.MustCompile(`\bsetFooter\s*\(`)
	reSetHeader      = regexp.MustCompile(`\bsetHeader\s*\(`)
	reSetWidgetCall  = regexp.MustCompile(`\bsetWidget\s*\(\s*`)
	reSetEditorComp  = regexp.MustCompile(`\bsetEditorComponent\s*\(`)
	reUICustom       = regexp.MustCompile(`\bui\.custom\s*\(`)
	rePanelConst     = regexp.MustCompile(`\b(?:export\s+)?(?:const|let|var)\s+(PANEL_[A-Za-z0-9_]+)\b`)
	reSidebarLayout  = regexp.MustCompile(`\bsidebarPanelLayout\b`)
	reSidebarObjInit = regexp.MustCompile(`\bsidebarPanelLayout\b[^={]*=\s*\{`)
	reSidebarArrInit = regexp.MustCompile(`\bsidebarPanelLayout\b[^=\[]*=\s*\[`)

	// Python tool patterns.
	rePyToolDecNamed   = regexp.MustCompile(`(?m)^[ \t]*@(?:[A-Za-z_]\w*\.)?tool\s*\(\s*(?:name\s*=\s*)?`)
	rePyToolDecBare    = regexp.MustCompile(`(?m)^[ \t]*@(?:[A-Za-z_]\w*\.)?tool(?:\s*\([^)]*\))?[ \t]*\r?\n(?:[ \t]*@[^\r\n]+\r?\n)*[ \t]*(?:async\s+)?def\s+([A-Za-z_]\w*)\s*\(`)
	rePyRegisterTool   = regexp.MustCompile(`\b(?:[A-Za-z_]\w*\.)?register_tool\s*\(\s*(?:name\s*=\s*)?`)
	reValidSurfaceSlug = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/+ -]*$`)
	reHexSHA40         = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
)

// Extract walks opts.SrcDir and deterministically extracts user-visible Pi
// extension / agent surfaces into a schema-valid portmap.SurfaceInventory.
func Extract(opts Options) (*portmap.SurfaceInventory, error) {
	if strings.TrimSpace(opts.SrcDir) == "" {
		return nil, fmt.Errorf("extract: SrcDir is required")
	}
	absDir, err := filepath.Abs(opts.SrcDir)
	if err != nil {
		return nil, fmt.Errorf("extract: resolve SrcDir %q: %w", opts.SrcDir, err)
	}
	info, err := os.Stat(absDir)
	if err != nil {
		return nil, fmt.Errorf("extract: stat SrcDir %q: %w", absDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("extract: SrcDir %q is not a directory", absDir)
	}

	upstream := detectUpstreamMeta(absDir, opts)
	includeDirs := normalizeDirList(opts.IncludeDirs)
	excludeDirs := normalizeDirList(opts.ExcludeDirs)

	byID := make(map[string]portmap.SurfaceItem)
	addItem := func(item portmap.SurfaceItem) {
		item.ID = strings.TrimSpace(item.ID)
		item.Name = strings.TrimSpace(item.Name)
		item.Category = strings.TrimSpace(item.Category)
		if item.ID == "" || item.Name == "" || item.Category == "" {
			return
		}
		if existing, exists := byID[item.ID]; exists {
			if existing.Description == "" && item.Description != "" {
				existing.Description = item.Description
				byID[item.ID] = existing
			}
			return
		}
		byID[item.ID] = item
	}

	err = filepath.WalkDir(absDir, func(fullPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if fullPath == absDir {
			return nil
		}
		relFS, err := filepath.Rel(absDir, fullPath)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(relFS)
		base := d.Name()

		if d.IsDir() {
			if defaultSkipDirs[base] || matchesExcludeDir(rel, base, excludeDirs) {
				return filepath.SkipDir
			}
			if len(includeDirs) > 0 && !dirAllowedByInclude(rel, includeDirs) {
				return filepath.SkipDir
			}
			return nil
		}

		if len(includeDirs) > 0 && !fileAllowedByInclude(rel, includeDirs) {
			return nil
		}
		if isTestFile(base) {
			return nil
		}

		ext := strings.ToLower(path.Ext(base))
		if ext == ".json" {
			if isThemeJSON(rel) {
				extractThemeFile(fullPath, rel, addItem)
			}
			return nil
		}

		isTSJS := ext == ".ts" || ext == ".tsx" || ext == ".js" || ext == ".mjs" || ext == ".cjs"
		isPy := ext == ".py"
		if !isTSJS && !isPy {
			return nil
		}

		// Record non-test source modules under src/.
		if modStem, ok := moduleStemUnderSrc(rel, ext); ok {
			addItem(portmap.SurfaceItem{
				ID:          "module:" + modStem,
				Category:    "module",
				Name:        modStem,
				UpstreamRef: rel,
			})
		}

		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return fmt.Errorf("extract: read %q: %w", rel, err)
		}
		src := string(raw)

		if isTSJS {
			clean := stripCommentsPreserveLines(src, false)
			extractTSJS(clean, rel, base, addItem)
		} else if isPy {
			clean := stripCommentsPreserveLines(src, true)
			extractPython(clean, rel, addItem)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	items := make([]portmap.SurfaceItem, 0, len(byID))
	for _, it := range byID {
		items = append(items, it)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Category != items[j].Category {
			return items[i].Category < items[j].Category
		}
		return items[i].ID < items[j].ID
	})

	return &portmap.SurfaceInventory{
		SchemaVersion: 1,
		Upstream:      upstream,
		Items:         items,
	}, nil
}

// GeneratePortMapSkeleton bootstraps a schema-valid portmap.PortMap with every
// item in inv initialized to portmap.StatusGap and a non-empty Why so it passes
// portmap.Verify immediately.
func GeneratePortMapSkeleton(inv *portmap.SurfaceInventory, agent, inventoryRelPath string) *portmap.PortMap {
	if strings.TrimSpace(inventoryRelPath) == "" {
		inventoryRelPath = "inventory.json"
	}
	pm := &portmap.PortMap{
		SchemaVersion: 1,
		Agent:         agent,
		InventoryFile: inventoryRelPath,
		Entries:       make([]portmap.MappingEntry, 0),
	}
	if inv == nil {
		return pm
	}
	pm.Entries = make([]portmap.MappingEntry, 0, len(inv.Items))
	for _, item := range inv.Items {
		pm.Entries = append(pm.Entries, portmap.MappingEntry{
			ID:       item.ID,
			Status:   portmap.StatusGap,
			Category: item.Category,
			Why:      "not yet ported",
		})
	}
	return pm
}

// --- Metadata auto-detection ---

func detectUpstreamMeta(absDir string, opts Options) portmap.UpstreamSource {
	meta := portmap.UpstreamSource{
		Name:      strings.TrimSpace(opts.Name),
		Version:   strings.TrimSpace(opts.Version),
		RepoURL:   strings.TrimSpace(opts.RepoURL),
		Commit:    strings.TrimSpace(opts.Commit),
		Extractor: "pig-porter/extract",
	}

	// Read package.json if any of Name/Version/RepoURL are missing.
	if meta.Name == "" || meta.Version == "" || meta.RepoURL == "" {
		if pkgName, pkgVer, pkgRepo := readPackageJSON(filepath.Join(absDir, "package.json")); true {
			if meta.Name == "" {
				meta.Name = pkgName
			}
			if meta.Version == "" {
				meta.Version = pkgVer
			}
			if meta.RepoURL == "" {
				meta.RepoURL = pkgRepo
			}
		}
	}

	// Read .git metadata if Commit or RepoURL are missing.
	if meta.Commit == "" || meta.RepoURL == "" {
		gitCommit, gitURL := readGitMetadata(absDir)
		if meta.Commit == "" {
			meta.Commit = gitCommit
		}
		if meta.RepoURL == "" {
			meta.RepoURL = gitURL
		}
	}

	if meta.Name == "" {
		meta.Name = filepath.Base(absDir)
	}
	return meta
}

func readPackageJSON(pkgPath string) (name, version, repoURL string) {
	raw, err := os.ReadFile(pkgPath)
	if err != nil {
		return "", "", ""
	}
	var pkg struct {
		Name       string          `json:"name"`
		Version    string          `json:"version"`
		Repository json.RawMessage `json:"repository"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return "", "", ""
	}
	name = strings.TrimSpace(pkg.Name)
	version = strings.TrimSpace(pkg.Version)
	if len(pkg.Repository) > 0 {
		var repoStr string
		if err := json.Unmarshal(pkg.Repository, &repoStr); err == nil {
			repoURL = normalizeRepoURL(repoStr)
		} else {
			var repoObj struct {
				URL string `json:"url"`
			}
			if err := json.Unmarshal(pkg.Repository, &repoObj); err == nil {
				repoURL = normalizeRepoURL(repoObj.URL)
			}
		}
	}
	return name, version, repoURL
}

func normalizeRepoURL(u string) string {
	u = strings.TrimSpace(u)
	u = strings.TrimPrefix(u, "git+")
	u = strings.TrimSuffix(u, ".git")
	if strings.HasPrefix(u, "github:") {
		u = "https://github.com/" + strings.TrimPrefix(u, "github:")
	}
	return u
}

func readGitMetadata(absDir string) (commit, repoURL string) {
	cur := absDir
	var gitPath string
	var info os.FileInfo
	for {
		cand := filepath.Join(cur, ".git")
		st, err := os.Stat(cand)
		if err == nil {
			gitPath = cand
			info = st
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", ""
		}
		cur = parent
	}
	gitDir := gitPath
	if !info.IsDir() {
		raw, err := os.ReadFile(gitPath)
		if err != nil {
			return "", ""
		}
		line := strings.TrimSpace(string(raw))
		if !strings.HasPrefix(line, "gitdir:") {
			return "", ""
		}
		target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if !filepath.IsAbs(target) {
			target = filepath.Join(absDir, target)
		}
		gitDir = filepath.Clean(target)
	}

	commonDir := gitDir
	if rawCommon, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		cd := strings.TrimSpace(string(rawCommon))
		if cd != "" {
			if !filepath.IsAbs(cd) {
				cd = filepath.Join(gitDir, cd)
			}
			commonDir = filepath.Clean(cd)
		}
	}

	commit = readGitHeadCommit(gitDir, commonDir)
	repoURL = readGitOriginURL(filepath.Join(commonDir, "config"))
	return commit, repoURL
}

func readGitHeadCommit(gitDir, commonDir string) string {
	rawHead, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(rawHead))
	if reHexSHA40.MatchString(head) {
		return head
	}
	if !strings.HasPrefix(head, "ref:") {
		return ""
	}
	ref := strings.TrimSpace(strings.TrimPrefix(head, "ref:"))
	for _, base := range []string{gitDir, commonDir} {
		refPath := filepath.Join(base, filepath.FromSlash(ref))
		if rawRef, err := os.ReadFile(refPath); err == nil {
			sha := strings.TrimSpace(string(rawRef))
			if reHexSHA40.MatchString(sha) {
				return sha
			}
		}
	}
	for _, base := range []string{gitDir, commonDir} {
		if sha := lookupPackedRef(filepath.Join(base, "packed-refs"), ref); sha != "" {
			return sha
		}
	}
	return ""
}

func lookupPackedRef(packedPath, ref string) string {
	raw, err := os.ReadFile(packedPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "^") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == ref && reHexSHA40.MatchString(fields[0]) {
			return fields[0]
		}
	}
	return ""
}

func readGitOriginURL(configPath string) string {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return ""
	}
	inOrigin := false
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			inOrigin = trimmed == `[remote "origin"]`
			continue
		}
		if !inOrigin {
			continue
		}
		if eq := strings.IndexByte(trimmed, '='); eq > 0 {
			key := strings.TrimSpace(trimmed[:eq])
			val := strings.TrimSpace(trimmed[eq+1:])
			if key == "url" && val != "" {
				return normalizeRepoURL(val)
			}
		}
	}
	return ""
}

// --- Path & filtering helpers ---

func normalizeDirList(dirs []string) []string {
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		cleaned := path.Clean(filepath.ToSlash(strings.TrimSpace(d)))
		cleaned = strings.TrimPrefix(cleaned, "./")
		cleaned = strings.Trim(cleaned, "/")
		if cleaned == "" || cleaned == "." {
			continue
		}
		out = append(out, cleaned)
	}
	return out
}

func matchesExcludeDir(rel, base string, excludeDirs []string) bool {
	for _, ex := range excludeDirs {
		if base == ex || rel == ex || strings.HasPrefix(rel, ex+"/") {
			return true
		}
	}
	return false
}

func dirAllowedByInclude(rel string, includeDirs []string) bool {
	for _, inc := range includeDirs {
		if rel == inc || strings.HasPrefix(rel, inc+"/") || strings.HasPrefix(inc, rel+"/") {
			return true
		}
	}
	return false
}

func fileAllowedByInclude(rel string, includeDirs []string) bool {
	for _, inc := range includeDirs {
		if rel == inc || strings.HasPrefix(rel, inc+"/") {
			return true
		}
	}
	return false
}

func isTestFile(base string) bool {
	lower := strings.ToLower(base)
	if strings.Contains(lower, ".test.") || strings.Contains(lower, ".spec.") {
		return true
	}
	if strings.HasSuffix(lower, "_test.py") || (strings.HasPrefix(lower, "test_") && strings.HasSuffix(lower, ".py")) {
		return true
	}
	return false
}

func isThemeJSON(rel string) bool {
	if !strings.HasSuffix(strings.ToLower(rel), ".json") {
		return false
	}
	dir := path.Dir(rel)
	return dir == "themes" || strings.HasSuffix(dir, "/themes")
}

func moduleStemUnderSrc(rel, ext string) (string, bool) {
	if !strings.HasPrefix(rel, "src/") {
		return "", false
	}
	sub := strings.TrimPrefix(rel, "src/")
	stem := strings.TrimSuffix(sub, ext)
	if stem == "" {
		return "", false
	}
	return stem, true
}

// --- Theme extraction ---

func extractThemeFile(fullPath, rel string, add func(portmap.SurfaceItem)) {
	stem := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
	if stem == "" {
		return
	}
	desc := ""
	if raw, err := os.ReadFile(fullPath); err == nil {
		var obj map[string]any
		if json.Unmarshal(raw, &obj) == nil {
			if d, ok := obj["description"].(string); ok {
				desc = strings.TrimSpace(d)
			}
		}
	}
	add(portmap.SurfaceItem{
		ID:          "theme:" + stem,
		Category:    "theme",
		Name:        stem,
		Description: desc,
		UpstreamRef: rel,
	})
}

// --- TS/JS extraction ---

func extractTSJS(src, rel, base string, add func(portmap.SurfaceItem)) {
	// 1. Tools: registerTool({ name: "..." })
	for _, loc := range reRegisterToolObj.FindAllStringIndex(src, -1) {
		openBrace := loc[1] - 1
		if body, ok := extractDelimited(src, openBrace, '{', '}'); ok {
			if name, ok := findTopLevelStringProp(body, "name"); ok {
				desc, _ := findTopLevelStringProp(body, "description")
				add(portmap.SurfaceItem{
					ID:          "tool:" + name,
					Category:    "tool",
					Name:        name,
					Description: desc,
					UpstreamRef: refAt(rel, src, loc[0]),
				})
			}
		}
	}

	// 1b. Tools: registerTool("...", ...) and pi.tool("...", ...) / tool("...", ...)
	for _, re := range []*regexp.Regexp{reRegisterToolCall, rePiToolCall} {
		for _, loc := range re.FindAllStringIndex(src, -1) {
			if name, ok := readStringLiteral(src, loc[1]); ok && isValidSlug(name) {
				add(portmap.SurfaceItem{
					ID:          "tool:" + name,
					Category:    "tool",
					Name:        name,
					UpstreamRef: refAt(rel, src, loc[0]),
				})
			}
		}
	}

	// 1c. Tools: tool definition objects/arrays with name + (parameters / execute).
	extractToolDefinitionObjects(src, rel, add)

	// 2. Commands: registerCommand("...", ...) and registerCommand({ name: "..." })
	for _, loc := range reRegisterCmdObj.FindAllStringIndex(src, -1) {
		openBrace := loc[1] - 1
		if body, ok := extractDelimited(src, openBrace, '{', '}'); ok {
			if name, ok := findTopLevelStringProp(body, "name"); ok {
				name = strings.TrimPrefix(name, "/")
				desc, _ := findTopLevelStringProp(body, "description")
				add(portmap.SurfaceItem{
					ID:          "command:" + name,
					Category:    "command",
					Name:        name,
					Description: desc,
					UpstreamRef: refAt(rel, src, loc[0]),
				})
			}
		}
	}
	for _, loc := range reRegisterCmdCall.FindAllStringIndex(src, -1) {
		if rawName, ok := readStringLiteral(src, loc[1]); ok {
			name := strings.TrimPrefix(rawName, "/")
			if name != "" {
				add(portmap.SurfaceItem{
					ID:          "command:" + name,
					Category:    "command",
					Name:        name,
					UpstreamRef: refAt(rel, src, loc[0]),
				})
			}
		}
	}

	// 3. Shortcuts: registerShortcut("...", ...) and registerShortcut({ key: "..." })
	for _, loc := range reRegisterShortObj.FindAllStringIndex(src, -1) {
		openBrace := loc[1] - 1
		if body, ok := extractDelimited(src, openBrace, '{', '}'); ok {
			key, ok := findTopLevelStringProp(body, "key")
			if !ok {
				key, ok = findTopLevelStringProp(body, "shortcut")
			}
			if ok && key != "" {
				desc, _ := findTopLevelStringProp(body, "description")
				add(portmap.SurfaceItem{
					ID:          "keybind:" + key,
					Category:    "keybind",
					Name:        key,
					Description: desc,
					UpstreamRef: refAt(rel, src, loc[0]),
				})
			}
		}
	}
	for _, loc := range reRegisterShortCal.FindAllStringIndex(src, -1) {
		if key, ok := readStringLiteral(src, loc[1]); ok && key != "" {
			add(portmap.SurfaceItem{
				ID:          "keybind:" + key,
				Category:    "keybind",
				Name:        key,
				UpstreamRef: refAt(rel, src, loc[0]),
			})
		}
	}

	// 4. Event hooks: pi.on("...", ...) and pi.events.on("...", ...)
	for _, loc := range rePiOnEventCall.FindAllStringIndex(src, -1) {
		if ev, ok := readStringLiteral(src, loc[1]); ok && ev != "" {
			add(portmap.SurfaceItem{
				ID:          "event:" + ev,
				Category:    "event",
				Name:        ev,
				UpstreamRef: refAt(rel, src, loc[0]),
			})
		}
	}

	// 5. Flags: registerFlag("...", ...) and registerFlag({ name: "..." })
	for _, loc := range reRegisterFlagObj.FindAllStringIndex(src, -1) {
		openBrace := loc[1] - 1
		if body, ok := extractDelimited(src, openBrace, '{', '}'); ok {
			if name, ok := findTopLevelStringProp(body, "name"); ok {
				desc, _ := findTopLevelStringProp(body, "description")
				add(portmap.SurfaceItem{
					ID:          "flag:" + name,
					Category:    "flag",
					Name:        name,
					Description: desc,
					UpstreamRef: refAt(rel, src, loc[0]),
				})
			}
		}
	}
	for _, loc := range reRegisterFlagCall.FindAllStringIndex(src, -1) {
		if name, ok := readStringLiteral(src, loc[1]); ok && name != "" {
			add(portmap.SurfaceItem{
				ID:          "flag:" + name,
				Category:    "flag",
				Name:        name,
				UpstreamRef: refAt(rel, src, loc[0]),
			})
		}
	}

	// 6. Config keys / presets.
	for _, loc := range reDefaultConfigDecl.FindAllStringIndex(src, -1) {
		openBrace := loc[1] - 1
		if body, ok := extractDelimited(src, openBrace, '{', '}'); ok {
			for _, prop := range listTopLevelObjectKeys(body) {
				add(portmap.SurfaceItem{
					ID:          "config:" + prop.key,
					Category:    "config",
					Name:        prop.key,
					UpstreamRef: refAt(rel, src, openBrace+1+prop.offset),
				})
			}
		}
	}
	for _, m := range rePresetConst.FindAllStringSubmatchIndex(src, -1) {
		name := src[m[2]:m[3]]
		add(portmap.SurfaceItem{
			ID:          "config:" + name,
			Category:    "config",
			Name:        name,
			UpstreamRef: refAt(rel, src, m[0]),
		})
	}
	if isConfigOrSettingsFile(base) {
		for _, loc := range rePresetsObject.FindAllStringIndex(src, -1) {
			openBrace := loc[1] - 1
			if body, ok := extractDelimited(src, openBrace, '{', '}'); ok {
				for _, prop := range listTopLevelObjectKeys(body) {
					add(portmap.SurfaceItem{
						ID:          "config:" + prop.key,
						Category:    "config",
						Name:        prop.key,
						UpstreamRef: refAt(rel, src, openBrace+1+prop.offset),
					})
				}
			}
		}
	}

	// 7. UI surfaces / panels / overlays.
	if loc := reSetFooter.FindStringIndex(src); loc != nil {
		add(portmap.SurfaceItem{
			ID:          "ui:footer",
			Category:    "ui",
			Name:        "footer",
			UpstreamRef: refAt(rel, src, loc[0]),
		})
	}
	if loc := reSetHeader.FindStringIndex(src); loc != nil {
		add(portmap.SurfaceItem{
			ID:          "ui:header",
			Category:    "ui",
			Name:        "header",
			UpstreamRef: refAt(rel, src, loc[0]),
		})
	}
	for _, loc := range reSetWidgetCall.FindAllStringIndex(src, -1) {
		name := "widget"
		id := "ui:widget"
		if w, ok := readStringLiteral(src, loc[1]); ok && w != "" {
			name = "widget:" + w
			id = "ui:widget:" + w
		}
		add(portmap.SurfaceItem{
			ID:          id,
			Category:    "ui",
			Name:        name,
			UpstreamRef: refAt(rel, src, loc[0]),
		})
	}
	if loc := reSetEditorComp.FindStringIndex(src); loc != nil {
		add(portmap.SurfaceItem{
			ID:          "ui:editor-component",
			Category:    "ui",
			Name:        "editor-component",
			UpstreamRef: refAt(rel, src, loc[0]),
		})
	}
	if loc := reUICustom.FindStringIndex(src); loc != nil {
		stem := strings.TrimSuffix(base, path.Ext(base))
		name := "custom:" + stem
		add(portmap.SurfaceItem{
			ID:          "ui:" + name,
			Category:    "ui",
			Name:        name,
			UpstreamRef: refAt(rel, src, loc[0]),
		})
	}
	for _, m := range rePanelConst.FindAllStringSubmatchIndex(src, -1) {
		name := src[m[2]:m[3]]
		add(portmap.SurfaceItem{
			ID:          "ui:" + name,
			Category:    "ui",
			Name:        name,
			UpstreamRef: refAt(rel, src, m[0]),
		})
	}
	if loc := reSidebarLayout.FindStringIndex(src); loc != nil {
		add(portmap.SurfaceItem{
			ID:          "ui:sidebarPanelLayout",
			Category:    "ui",
			Name:        "sidebarPanelLayout",
			UpstreamRef: refAt(rel, src, loc[0]),
		})
		for _, oLoc := range reSidebarObjInit.FindAllStringIndex(src, -1) {
			openBrace := oLoc[1] - 1
			if body, ok := extractDelimited(src, openBrace, '{', '}'); ok {
				for _, prop := range listTopLevelObjectKeys(body) {
					add(portmap.SurfaceItem{
						ID:          "ui:panel:" + prop.key,
						Category:    "ui",
						Name:        prop.key,
						UpstreamRef: refAt(rel, src, openBrace+1+prop.offset),
					})
				}
			}
		}
		for _, aLoc := range reSidebarArrInit.FindAllStringIndex(src, -1) {
			openBracket := aLoc[1] - 1
			if body, ok := extractDelimited(src, openBracket, '[', ']'); ok {
				extractNamedObjectsFromBlock(body, openBracket+1, src, rel, "ui:panel:", "ui", add)
			}
		}
	}
}

func extractToolDefinitionObjects(src, rel string, add func(portmap.SurfaceItem)) {
	n := len(src)
	inStr := byte(0)
	for i := 0; i < n; i++ {
		c := src[i]
		if inStr != 0 {
			if c == '\\' {
				i++
				continue
			}
			if c == inStr {
				inStr = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			inStr = c
			continue
		}
		if c != '{' {
			continue
		}
		body, ok := extractDelimited(src, i, '{', '}')
		if !ok {
			continue
		}
		if !hasTopLevelProp(body, "parameters") && !hasTopLevelProp(body, "execute") {
			continue
		}
		name, ok := findTopLevelStringProp(body, "name")
		if !ok || !isValidSlug(name) {
			continue
		}
		desc, _ := findTopLevelStringProp(body, "description")
		add(portmap.SurfaceItem{
			ID:          "tool:" + name,
			Category:    "tool",
			Name:        name,
			Description: desc,
			UpstreamRef: refAt(rel, src, i),
		})
	}
}

func extractNamedObjectsFromBlock(block string, baseOffset int, fullSrc, rel, idPrefix, category string, add func(portmap.SurfaceItem)) {
	n := len(block)
	inStr := byte(0)
	for i := 0; i < n; i++ {
		c := block[i]
		if inStr != 0 {
			if c == '\\' {
				i++
				continue
			}
			if c == inStr {
				inStr = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			inStr = c
			continue
		}
		if c != '{' {
			continue
		}
		body, ok := extractDelimited(block, i, '{', '}')
		if !ok {
			continue
		}
		name, ok := findTopLevelStringProp(body, "id")
		if !ok {
			name, ok = findTopLevelStringProp(body, "name")
		}
		if ok && isValidSlug(name) {
			add(portmap.SurfaceItem{
				ID:          idPrefix + name,
				Category:    category,
				Name:        name,
				UpstreamRef: refAt(rel, fullSrc, baseOffset+i),
			})
		}
		i += len(body) + 1
	}
}

// --- Python extraction ---

func extractPython(src, rel string, add func(portmap.SurfaceItem)) {
	// Track lines already matched by named @tool("...") decorators so bare @tool
	// doesn't also register the underlying function name.
	namedLines := make(map[int]bool)

	for _, loc := range rePyToolDecNamed.FindAllStringIndex(src, -1) {
		if name, ok := readStringLiteral(src, loc[1]); ok && isValidSlug(name) {
			line := lineNumberAt(src, loc[0])
			namedLines[line] = true
			add(portmap.SurfaceItem{
				ID:          "tool:" + name,
				Category:    "tool",
				Name:        name,
				UpstreamRef: fmt.Sprintf("%s:%d", rel, line),
			})
		}
	}

	for _, m := range rePyToolDecBare.FindAllStringSubmatchIndex(src, -1) {
		line := lineNumberAt(src, m[0])
		if namedLines[line] {
			continue
		}
		name := src[m[2]:m[3]]
		if isValidSlug(name) {
			add(portmap.SurfaceItem{
				ID:          "tool:" + name,
				Category:    "tool",
				Name:        name,
				UpstreamRef: fmt.Sprintf("%s:%d", rel, line),
			})
		}
	}

	for _, loc := range rePyRegisterTool.FindAllStringIndex(src, -1) {
		if name, ok := readStringLiteral(src, loc[1]); ok && isValidSlug(name) {
			add(portmap.SurfaceItem{
				ID:          "tool:" + name,
				Category:    "tool",
				Name:        name,
				UpstreamRef: refAt(rel, src, loc[0]),
			})
		}
	}
}

// --- Lightweight JS/TS/Python lexical helpers ---

func isConfigOrSettingsFile(base string) bool {
	stem := strings.ToLower(strings.TrimSuffix(base, path.Ext(base)))
	return stem == "config" || stem == "settings" || strings.HasSuffix(stem, "-config") || strings.HasSuffix(stem, "_config")
}

func isValidSlug(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && len(s) <= 128 && reValidSurfaceSlug.MatchString(s)
}

func lineNumberAt(src string, offset int) int {
	if offset < 0 {
		offset = 0
	}
	if offset > len(src) {
		offset = len(src)
	}
	return 1 + strings.Count(src[:offset], "\n")
}

func refAt(rel, src string, offset int) string {
	return fmt.Sprintf("%s:%d", rel, lineNumberAt(src, offset))
}

// stripCommentsPreserveLines replaces comments with spaces while keeping '\n'
// intact so byte offsets map to exact original line numbers.
func stripCommentsPreserveLines(src string, isPython bool) string {
	b := []byte(src)
	n := len(b)
	i := 0
	for i < n {
		c := b[i]
		if isPython {
			// Python triple-quoted strings.
			if (c == '\'' || c == '"') && i+2 < n && b[i+1] == c && b[i+2] == c {
				q := c
				i += 3
				for i < n {
					if b[i] == '\\' && i+1 < n {
						i += 2
						continue
					}
					if i+2 < n && b[i] == q && b[i+1] == q && b[i+2] == q {
						i += 3
						break
					}
					i++
				}
				continue
			}
			if c == '\'' || c == '"' {
				q := c
				i++
				for i < n && b[i] != '\n' {
					if b[i] == '\\' && i+1 < n {
						i += 2
						continue
					}
					if b[i] == q {
						i++
						break
					}
					i++
				}
				continue
			}
			if c == '#' {
				for i < n && b[i] != '\n' {
					b[i] = ' '
					i++
				}
				continue
			}
			i++
			continue
		}

		// TS/JS strings & template literals.
		if c == '\'' || c == '"' || c == '`' {
			q := c
			i++
			for i < n {
				if b[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if b[i] == q {
					i++
					break
				}
				if q != '`' && b[i] == '\n' {
					break
				}
				i++
			}
			continue
		}
		// Line comment //
		if c == '/' && i+1 < n && b[i+1] == '/' {
			for i < n && b[i] != '\n' {
				b[i] = ' '
				i++
			}
			continue
		}
		// Block comment /* ... */
		if c == '/' && i+1 < n && b[i+1] == '*' {
			b[i] = ' '
			b[i+1] = ' '
			i += 2
			for i < n {
				if b[i] == '*' && i+1 < n && b[i+1] == '/' {
					b[i] = ' '
					b[i+1] = ' '
					i += 2
					break
				}
				if b[i] != '\n' {
					b[i] = ' '
				}
				i++
			}
			continue
		}
		i++
	}
	return string(b)
}

// extractDelimited returns the interior slice between matching openCh/closeCh
// starting at openIdx, skipping string literals.
func extractDelimited(src string, openIdx int, openCh, closeCh byte) (string, bool) {
	if openIdx < 0 || openIdx >= len(src) || src[openIdx] != openCh {
		return "", false
	}
	depth := 0
	inStr := byte(0)
	for i := openIdx; i < len(src); i++ {
		c := src[i]
		if inStr != 0 {
			if c == '\\' {
				i++
				continue
			}
			if c == inStr {
				inStr = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			inStr = c
			continue
		}
		if c == openCh {
			depth++
		} else if c == closeCh {
			depth--
			if depth == 0 {
				return src[openIdx+1 : i], true
			}
		}
	}
	return "", false
}

type objectKey struct {
	key    string
	offset int
}

// listTopLevelObjectKeys parses top-level property keys inside a JS/TS object
// literal body (excluding the outer '{' and '}').
func listTopLevelObjectKeys(body string) []objectKey {
	var keys []objectKey
	n := len(body)
	i := 0
	for i < n {
		i = skipWSAndCommas(body, i)
		if i >= n {
			break
		}
		// Skip spread properties (`...other`).
		if i+2 < n && body[i] == '.' && body[i+1] == '.' && body[i+2] == '.' {
			i = skipToNextTopLevelComma(body, i)
			continue
		}
		// Skip async/get/set modifiers before method definitions.
		keyStart := i
		key, nextIdx, ok := readObjectKey(body, i)
		if !ok {
			i = skipToNextTopLevelComma(body, i)
			continue
		}
		i = skipWS(body, nextIdx)
		if (key == "async" || key == "get" || key == "set") && i < n && isIdentStart(body[i]) {
			keyStart = i
			key, nextIdx, ok = readObjectKey(body, i)
			if !ok {
				i = skipToNextTopLevelComma(body, i)
				continue
			}
			i = skipWS(body, nextIdx)
		}
		if i < n && (body[i] == ':' || body[i] == '(' || body[i] == ',') {
			keys = append(keys, objectKey{key: key, offset: keyStart})
		}
		i = skipToNextTopLevelComma(body, i)
	}
	return keys
}

func hasTopLevelProp(body, target string) bool {
	for _, prop := range listTopLevelObjectKeys(body) {
		if prop.key == target {
			return true
		}
	}
	return false
}

// findTopLevelStringProp returns the string literal value of a top-level
// property `target: "..."` inside a JS/TS object literal body.
func findTopLevelStringProp(body, target string) (string, bool) {
	n := len(body)
	i := 0
	for i < n {
		i = skipWSAndCommas(body, i)
		if i >= n {
			break
		}
		if i+2 < n && body[i] == '.' && body[i+1] == '.' && body[i+2] == '.' {
			i = skipToNextTopLevelComma(body, i)
			continue
		}
		key, nextIdx, ok := readObjectKey(body, i)
		if !ok {
			i = skipToNextTopLevelComma(body, i)
			continue
		}
		i = skipWS(body, nextIdx)
		if key == target && i < n && body[i] == ':' {
			valIdx := skipWS(body, i+1)
			if val, ok := readStringLiteral(body, valIdx); ok {
				return val, true
			}
		}
		i = skipToNextTopLevelComma(body, i)
	}
	return "", false
}

func readObjectKey(s string, i int) (key string, next int, ok bool) {
	if i >= len(s) {
		return "", i, false
	}
	if s[i] == '\'' || s[i] == '"' {
		q := s[i]
		j := i + 1
		for j < len(s) && s[j] != q {
			if s[j] == '\\' {
				j++
			}
			j++
		}
		if j < len(s) {
			return s[i+1 : j], j + 1, true
		}
		return "", i, false
	}
	if !isIdentStart(s[i]) {
		return "", i, false
	}
	j := i + 1
	for j < len(s) && isIdentPart(s[j]) {
		j++
	}
	return s[i:j], j, true
}

func readStringLiteral(s string, i int) (string, bool) {
	if i >= len(s) {
		return "", false
	}
	q := s[i]
	if q != '\'' && q != '"' && q != '`' {
		return "", false
	}
	var out strings.Builder
	for j := i + 1; j < len(s); j++ {
		c := s[j]
		if c == '\\' && j+1 < len(s) {
			j++
			out.WriteByte(s[j])
			continue
		}
		if c == q {
			val := out.String()
			if q == '`' && strings.Contains(val, "${") {
				return "", false
			}
			return val, true
		}
		if c == '\n' && q != '`' {
			return "", false
		}
		out.WriteByte(c)
	}
	return "", false
}

func skipWS(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
		i++
	}
	return i
}

func skipWSAndCommas(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n' || s[i] == ',' || s[i] == ';') {
		i++
	}
	return i
}

func skipToNextTopLevelComma(s string, i int) int {
	depthBrace := 0
	depthBracket := 0
	depthParen := 0
	inStr := byte(0)
	for i < len(s) {
		c := s[i]
		if inStr != 0 {
			if c == '\\' {
				i += 2
				continue
			}
			if c == inStr {
				inStr = 0
			}
			i++
			continue
		}
		switch c {
		case '\'', '"', '`':
			inStr = c
		case '{':
			depthBrace++
		case '}':
			if depthBrace > 0 {
				depthBrace--
			}
		case '[':
			depthBracket++
		case ']':
			if depthBracket > 0 {
				depthBracket--
			}
		case '(':
			depthParen++
		case ')':
			if depthParen > 0 {
				depthParen--
			}
		case ',':
			if depthBrace == 0 && depthBracket == 0 && depthParen == 0 {
				return i + 1
			}
		}
		i++
	}
	return i
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}
