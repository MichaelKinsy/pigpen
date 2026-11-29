//go:build windows

package pi_subagents

// The Windows half of the inspect tab: finding wt.exe itself (never trusting the caller's PATH), the blocking hold
// (read-only snapshots) and the spawn.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// findWindowsTerminal locates wt.exe for the launch: exec.LookPath first, then the WindowsApps execution alias
// (created for every install even when the process's PATH lacks it — the pig TUI's environment often does), then
// the installed package named by the AppX registry. The result is always an absolute path.
func findWindowsTerminal() (string, error) {
	if p, err := inspectLookPath("wt.exe"); err == nil && p != "" {
		return p, nil
	}
	if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
		alias := filepath.Join(dir, "Microsoft", "WindowsApps", "wt.exe")
		if st, err := os.Stat(alias); err == nil && !st.IsDir() && (st.Size() > 0 || st.Mode()&os.ModeSymlink != 0) {
			// a disabled execution alias is a plain 0-byte file; an enabled one resolves to the package executable
			return alias, nil
		}
	}
	if p, err := windowsTerminalPackagePath(); err == nil {
		return p, nil
	}
	return "", errors.New("wt.exe was not found (PATH, the WindowsApps alias and the installed package)")
}

// keyRead is the registry access the family lookup needs (KEY_READ; syscall does not export it on every Go version).
const keyRead = 0x20019

// windowsTerminalPackagePath names the installed package through the AppX registry: the family key holds the
// PackageFullName, and %ProgramFiles%\\WindowsApps\\<name>\\wt.exe is the executable. The WindowsApps directory
// itself cannot be enumerated (TrustedInstaller owns it), so the registry is what knows the package's name.
func windowsTerminalPackagePath() (string, error) {
	const families = `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Families`
	var root syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, syscall.StringToUTF16Ptr(families), 0, keyRead, &root); err != nil {
		return "", err
	}
	defer syscall.RegCloseKey(root)
	for i := uint32(0); ; i++ {
		name := make([]uint16, 256)
		length := uint32(len(name) - 1)
		if err := syscall.RegEnumKeyEx(root, i, &name[0], &length, nil, nil, nil, nil); err != nil {
			return "", fmt.Errorf("no Windows Terminal package: %w", err)
		}
		family := syscall.UTF16ToString(name[:length])
		if !strings.HasPrefix(family, "Microsoft.WindowsTerminal") {
			continue
		}
		var key syscall.Handle
		if err := syscall.RegOpenKeyEx(root, syscall.StringToUTF16Ptr(families+`\`+family), 0, keyRead, &key); err != nil {
			continue
		}
		fullName, err := reg_SZ(key, "PackageFullName")
		syscall.RegCloseKey(key)
		if err != nil || fullName == "" {
			continue
		}
		programFiles := os.Getenv("ProgramFiles")
		if programFiles == "" {
			programFiles = `C:\Program Files`
		}
		pkg := filepath.Join(programFiles, "WindowsApps", fullName, "wt.exe")
		if fileExists(pkg) {
			return pkg, nil
		}
	}
}

// reg_SZ reads a REG_SZ value as a Go string.
func reg_SZ(key syscall.Handle, name string) (string, error) {
	var typ, size uint32
	if err := syscall.RegQueryValueEx(key, syscall.StringToUTF16Ptr(name), nil, &typ, nil, &size); err != nil {
		return "", err
	}
	if typ != syscall.REG_SZ || size == 0 {
		return "", fmt.Errorf("%s is not a REG_SZ", name)
	}
	buf := make([]byte, size)
	if err := syscall.RegQueryValueEx(key, syscall.StringToUTF16Ptr(name), nil, &typ, &buf[0], &size); err != nil {
		return "", err
	}
	u16 := make([]uint16, len(buf)/2)
	for i := range u16 {
		u16[i] = uint16(buf[2*i]) | uint16(buf[2*i+1])<<8
	}
	return strings.TrimRight(syscall.UTF16ToString(u16), "\x00"), nil
}

// openInspectHold opens the copy so others may READ it but never write it: our share mode omits FILE_SHARE_WRITE,
// and pig re-opens the file for every appended record (codingagent session.go appendSessionLine), so the tab's
// every write-open fails with a sharing violation while its reads of the history succeed. Go's os.OpenFile cannot
// express this — it always shares read and write.
func openInspectHold(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p,
		syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ, // no FILE_SHARE_WRITE: writers are denied
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

// spawnWindowsTerminalTab starts wt.exe with the command; wt returns as soon as it hands the command to the
// terminal, so the child is reaped in the background and never outlives the wait.
func spawnWindowsTerminalTab(argv []string) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} // no console flash from the launcher
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
