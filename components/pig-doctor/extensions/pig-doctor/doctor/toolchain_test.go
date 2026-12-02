package doctor

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLookPathWindows(t *testing.T) {
	type fileSpec struct {
		dir   int
		name  string
		isDir bool
		mode  os.FileMode
	}
	tests := []struct {
		name     string
		files    []fileSpec
		env      func(dirs []string) []string
		query    string
		wantDir  int // -1 means expect empty string
		wantFile string
	}{
		{
			name: "finds go.exe with 0644 and default PATHEXT",
			files: []fileSpec{
				{dir: 0, name: "go.exe", mode: 0o644},
			},
			env: func(dirs []string) []string {
				return []string{"PATH=" + dirs[0]}
			},
			query:    "go",
			wantDir:  0,
			wantFile: "go.exe",
		},
		{
			name: "handles mixed-case Path and PathExt env keys with custom .cmd",
			files: []fileSpec{
				{dir: 0, name: "go.cmd", mode: 0o644},
			},
			env: func(dirs []string) []string {
				return []string{"Path=" + dirs[0], "PathExt=.CMD;.BAT"}
			},
			query:    "go",
			wantDir:  0,
			wantFile: "go.cmd",
		},
		{
			name: "skips directory matching go.exe and finds file in next PATH dir",
			files: []fileSpec{
				{dir: 0, name: "go.exe", isDir: true, mode: 0o755},
				{dir: 1, name: "go.exe", mode: 0o644},
			},
			env: func(dirs []string) []string {
				return []string{"Path=" + strings.Join(dirs, ";")}
			},
			query:    "go",
			wantDir:  1,
			wantFile: "go.exe",
		},
		{
			name: "does not append PATHEXT when name already has extension",
			files: []fileSpec{
				{dir: 0, name: "go.exe", mode: 0o644},
			},
			env: func(dirs []string) []string {
				return []string{"PATH=" + dirs[0], "PATHEXT=.CMD"}
			},
			query:    "go.exe",
			wantDir:  0,
			wantFile: "go.exe",
		},
		{
			name: "respects PATHEXT order",
			files: []fileSpec{
				{dir: 0, name: "go.cmd", mode: 0o644},
				{dir: 0, name: "go.exe", mode: 0o644},
			},
			env: func(dirs []string) []string {
				return []string{"PATH=" + dirs[0], "PATHEXT=.CMD;.EXE"}
			},
			query:    "go",
			wantDir:  0,
			wantFile: "go.cmd",
		},
		{
			name: "returns empty when only non-PATHEXT extension exists",
			files: []fileSpec{
				{dir: 0, name: "go.txt", mode: 0o644},
			},
			env: func(dirs []string) []string {
				return []string{"PATH=" + dirs[0]}
			},
			query:   "go",
			wantDir: -1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dirs := []string{t.TempDir(), t.TempDir()}
			for _, f := range tc.files {
				p := filepath.Join(dirs[f.dir], f.name)
				if f.isDir {
					if err := os.Mkdir(p, f.mode); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := os.WriteFile(p, []byte("stub"), f.mode); err != nil {
						t.Fatal(err)
					}
				}
			}
			got := lookPathForOS("windows", tc.env(dirs), tc.query)
			want := ""
			if tc.wantDir >= 0 {
				want = filepath.Join(dirs[tc.wantDir], tc.wantFile)
			}
			if got != want {
				t.Fatalf("lookPathForOS(windows, %q) = %q, want %q", tc.query, got, want)
			}
		})
	}
}

func TestLookPathPOSIX(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows os.Stat does not report POSIX execute bits")
	}

	type fileSpec struct {
		dir   int
		name  string
		isDir bool
		mode  os.FileMode
	}
	tests := []struct {
		name     string
		files    []fileSpec
		query    string
		wantDir  int // -1 means expect empty string
		wantFile string
	}{
		{
			name: "finds executable go with 0755",
			files: []fileSpec{
				{dir: 0, name: "go", mode: 0o755},
			},
			query:    "go",
			wantDir:  0,
			wantFile: "go",
		},
		{
			name: "ignores non-executable 0644 file",
			files: []fileSpec{
				{dir: 0, name: "go", mode: 0o644},
			},
			query:   "go",
			wantDir: -1,
		},
		{
			name: "ignores directory with 0755 and finds executable in next dir",
			files: []fileSpec{
				{dir: 0, name: "go", isDir: true, mode: 0o755},
				{dir: 1, name: "go", mode: 0o755},
			},
			query:    "go",
			wantDir:  1,
			wantFile: "go",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dirs := []string{t.TempDir(), t.TempDir()}
			for _, f := range tc.files {
				p := filepath.Join(dirs[f.dir], f.name)
				if f.isDir {
					if err := os.Mkdir(p, f.mode); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := os.WriteFile(p, []byte("stub"), f.mode); err != nil {
						t.Fatal(err)
					}
					if err := os.Chmod(p, f.mode); err != nil {
						t.Fatal(err)
					}
				}
			}
			env := []string{"PATH=" + strings.Join(dirs, ":")}
			got := lookPathForOS("linux", env, tc.query)
			want := ""
			if tc.wantDir >= 0 {
				want = filepath.Join(dirs[tc.wantDir], tc.wantFile)
			}
			if got != want {
				t.Fatalf("lookPathForOS(linux, %q) = %q, want %q", tc.query, got, want)
			}
		})
	}
}
