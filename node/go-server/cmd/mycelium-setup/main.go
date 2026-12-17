// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Command mycelium-setup is the one-double-click installer for the
// Mycelium node + tray on Windows. It bundles the mycelium-node and
// mycelium-tray binaries via go:embed and extracts them to a per-user
// install directory at runtime.
//
// Build via scripts/build-installer.ps1, which stages the binaries into
// embedded/ before invoking `go build`.
//
// Usage:
//
//	Mycelium-Setup.exe              install (interactive prompt on Windows)
//	Mycelium-Setup.exe --silent     install with defaults, no prompts
//	Mycelium-Setup.exe --uninstall  remove binaries + PATH + shortcuts
//	Mycelium-Setup.exe --prefix DIR install to a custom directory
package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// version is set via -ldflags at release time.
var version = "dev"

// embeddedBins contains the binaries to extract. The build script
// stages mycelium-node.exe and mycelium-tray.exe into ./embedded/
// before `go build` runs. This embed.FS includes both at compile time.
//
//go:embed embedded
var embeddedBins embed.FS

const (
	defaultDirNameWindows = "Mycelium"
	tasksTaskName         = "MyceliumTray"
	startMenuFolder       = "Mycelium"
)

func main() {
	defaultInvite := decodeInviteFromArgv0()
	var (
		silent     = flag.Bool("silent", false, "Install with defaults, no prompts")
		uninstall  = flag.Bool("uninstall", false, "Remove a previous install")
		prefix     = flag.String("prefix", "", "Install directory (default: per-platform location)")
		noTray     = flag.Bool("no-tray", false, "Do not auto-launch the tray after install")
		noStart    = flag.Bool("no-startup", false, "Do not register the tray to run at login")
		showVer    = flag.Bool("version", false, "Print version and exit")
		inviteFrom = flag.String("invite-from", defaultInvite,
			"Auto-pair with this peer after install (host:port). Pre-filled when the installer was downloaded from a Mycelium /welcome page.")
	)
	flag.Parse()

	if *showVer {
		fmt.Printf("mycelium-setup %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return
	}

	dir := *prefix
	if dir == "" {
		dir = defaultInstallDir()
	}

	if *uninstall {
		if err := runUninstall(dir, !*silent); err != nil {
			fail("uninstall failed: "+err.Error(), *silent)
		}
		if !*silent {
			ok("Mycelium uninstalled.\nYour node-config.yaml was kept; delete %APPDATA%\\Mycelium\\ if you want to start fresh.")
		}
		return
	}

	prompt := "Install Mycelium to " + dir + "?"
	if *inviteFrom != "" {
		prompt += "\n\nAfter install, this device will auto-join the mesh of: " + *inviteFrom
	}
	if !*silent && !confirm(prompt) {
		return
	}

	if err := runInstall(installOptions{
		Prefix:       dir,
		LaunchTray:   !*noTray,
		StartAtLogin: !*noStart,
		Interactive:  !*silent,
		InviteFrom:   *inviteFrom,
	}); err != nil {
		fail("install failed: "+err.Error(), *silent)
	}
}

// =====================================================================
// install
// =====================================================================

type installOptions struct {
	Prefix       string
	LaunchTray   bool
	StartAtLogin bool
	Interactive  bool
	InviteFrom   string // optional host:port to peer with after install
}

func runInstall(opt installOptions) error {
	if err := os.MkdirAll(opt.Prefix, 0o755); err != nil {
		return fmt.Errorf("create install dir: %w", err)
	}

	// Extract embedded binaries.
	// Stage a downloads/ subdirectory so the installed mycelium-node
	// can serve binaries to friends out-of-the-box. The welcome page
	// looks here first; the bare-binary daemons land here too.
	downloadsDir := filepath.Join(opt.Prefix, "downloads")
	if err := os.MkdirAll(downloadsDir, 0o755); err != nil {
		return fmt.Errorf("create downloads dir: %w", err)
	}

	count := 0
	err := fs.WalkDir(embeddedBins, "embedded", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		base := filepath.Base(path)
		if !strings.HasSuffix(strings.ToLower(base), ".exe") &&
			!isUnixExecutable(base) {
			return nil
		}
		data, rerr := embeddedBins.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		// Always stage into downloads/ so the welcome page can offer
		// every supported platform to invited friends.
		if werr := os.WriteFile(filepath.Join(downloadsDir, base), data, 0o755); werr != nil {
			return werr
		}
		// Primary copy: only the running OS's binaries land in the
		// install prefix as the canonical mycelium-node.exe / mycelium-tray.exe
		// (others would just sit unused at the top level).
		isCurrentPlatform := strings.Contains(base, currentPlatformToken()) ||
			(runtime.GOOS == "windows" && strings.HasSuffix(base, ".exe") &&
				!strings.Contains(base, "linux") && !strings.Contains(base, "darwin"))
		if isCurrentPlatform {
			dest := filepath.Join(opt.Prefix, sanitizedExeName(base))
			if werr := os.WriteFile(dest, data, 0o755); werr != nil {
				return werr
			}
		}
		count++
		return nil
	})
	if err != nil {
		return fmt.Errorf("extract: %w", err)
	}
	if count == 0 {
		return fmt.Errorf("no embedded binaries found; did you build with scripts/build-installer.ps1?")
	}

	// Self-copy the running Mycelium-Setup.exe into downloads/ so
	// invited friends can grab the polished installer instead of just
	// the bare daemon. Solves the chicken-and-egg of "I can't embed
	// myself in myself."
	if runtime.GOOS == "windows" {
		if selfPath, err := os.Executable(); err == nil {
			if data, err := os.ReadFile(selfPath); err == nil {
				_ = os.WriteFile(filepath.Join(downloadsDir, "Mycelium-Setup.exe"), data, 0o755)
			}
		}
	}

	// Add to user PATH.
	if err := addUserPath(opt.Prefix); err != nil {
		warn("could not add to PATH: " + err.Error())
	}

	// Run mycelium-node init.
	nodeBin := filepath.Join(opt.Prefix, nodeBinName())
	if _, err := os.Stat(nodeBin); err == nil {
		cmd := exec.Command(nodeBin, "init", "--force")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			warn("mycelium-node init failed: " + err.Error())
		}
	}

	// Optional: set up the distributed AI mesh (Gemma-4-26B-A4B
	// across mesh peers). This is a separate question from the base
	// install because (a) it needs an NVIDIA GPU and a downloaded
	// model checkpoint, and (b) operators on a coordinator-only
	// device should be able to skip it. We delegate to the
	// mycelium-mesh-setup.sh helper which does the hardware probe,
	// shard math, mesh.yaml write, and optional systemd enable.
	setupHelper := filepath.Join(opt.Prefix, "scripts", "mycelium-mesh-setup.sh")
	if _, err := os.Stat(setupHelper); err == nil {
		if opt.Interactive {
			if confirm("Set up tactical AI mesh now? (requires NVIDIA GPU + Gemma-4 checkpoint)") {
				args := []string{setupHelper}
				cmd := exec.Command("bash", args...)
				cmd.Stdout = os.Stdout
				cmd.Stderr = os.Stderr
				cmd.Stdin = os.Stdin
				if err := cmd.Run(); err != nil {
					warn("AI mesh setup did not complete: " + err.Error() +
						" (you can re-run later: " + setupHelper + ")")
				} else {
					ok("Tactical AI mesh configured. Start it from the tray menu " +
						"or with: mycelium-ai start")
				}
			}
		}
	}

	// Shortcuts.
	if runtime.GOOS == "windows" {
		trayBin := filepath.Join(opt.Prefix, trayBinName())
		if _, err := os.Stat(trayBin); err == nil {
			if err := createStartMenuShortcut(trayBin, "Mycelium Tray"); err != nil {
				warn("Start Menu shortcut failed: " + err.Error())
			}
			if opt.StartAtLogin {
				if err := registerScheduledTask(trayBin); err != nil {
					warn("Run-at-login registration failed: " + err.Error())
				}
			}
			if opt.LaunchTray {
				_ = exec.Command(trayBin).Start()
			}
		}
	}

	// Auto-pair with the inviter if we have one. Wait briefly for the
	// node to come up (it's started by the tray we just launched, or by
	// the user's own start command), then POST the invite address as a
	// peer.
	if opt.InviteFrom != "" {
		go autoPairAfterInstall(opt.InviteFrom)
	}

	msg := fmt.Sprintf("Mycelium installed to %s\n\nDashboard: http://127.0.0.1:8092/dashboard\nCLI: open a new terminal and run 'mycelium-node status'\n\nThe tray icon should now appear in your notification area.", opt.Prefix)
	if opt.InviteFrom != "" {
		msg += fmt.Sprintf("\n\nAuto-pairing with: %s (peer will appear in your dashboard within ~30 seconds).", opt.InviteFrom)
	}
	if opt.Interactive {
		ok(msg)
	} else {
		fmt.Println(msg)
	}
	return nil
}

// =====================================================================
// uninstall
// =====================================================================

func runUninstall(dir string, interactive bool) error {
	if interactive && !confirm("Remove Mycelium from "+dir+"?\n\n(node-config.yaml is kept by default; you can delete it manually.)") {
		return fmt.Errorf("cancelled")
	}

	// Stop processes.
	for _, p := range []string{nodeBinName(), trayBinName()} {
		_ = exec.Command("taskkill", "/F", "/IM", p).Run()
	}

	// Remove install dir.
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove %s: %w", dir, err)
	}

	// Remove from user PATH.
	_ = removeUserPath(dir)

	// Remove Scheduled Task + Start Menu shortcut.
	if runtime.GOOS == "windows" {
		_ = exec.Command("schtasks", "/Delete", "/TN", tasksTaskName, "/F").Run()
		removeStartMenuShortcut("Mycelium Tray")
	}
	return nil
}

// =====================================================================
// invite parsing + auto-pair
// =====================================================================

// decodeInviteFromArgv0 returns the inviter host:port encoded in the
// running binary's filename (per the welcome handler's encoding), or
// empty string if no invite is embedded.
//
// The welcome page rewrites Content-Disposition so the downloaded file
// is named like "Mycelium-Setup--inv-100.90.15.26__8092.exe". The
// "__" sequence decodes back to ":" since neither IPv4 hosts nor port
// numbers contain underscores.
func decodeInviteFromArgv0() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	base := filepath.Base(exe)
	const sep = "--inv-"
	idx := strings.Index(base, sep)
	if idx == -1 {
		return ""
	}
	tail := base[idx+len(sep):]
	// Only strip known exe extensions; the address itself may contain
	// dots (IPv4) which must be preserved.
	for _, ext := range []string{".exe"} {
		if strings.HasSuffix(tail, ext) {
			tail = tail[:len(tail)-len(ext)]
			break
		}
	}
	if tail == "" {
		return ""
	}
	return strings.ReplaceAll(tail, "__", ":")
}

// autoPairAfterInstall waits for the local mycelium-node to be reachable
// at http://127.0.0.1:8092 (the default port; we don't currently know
// the actual configured port from inside Setup), then POSTs the invite
// address. Best-effort: silently gives up after ~60 seconds.
func autoPairAfterInstall(addr string) {
	deadline := time.Now().Add(60 * time.Second)
	client := &http.Client{Timeout: 3 * time.Second}
	const localBase = "http://127.0.0.1:8092"
	for time.Now().Before(deadline) {
		resp, err := client.Get(localBase + "/health")
		if err == nil && resp.StatusCode == 200 {
			resp.Body.Close()
			body, _ := json.Marshal(map[string]string{"address": addr})
			_, _ = client.Post(localBase+"/mesh/peers", "application/json", bytes.NewReader(body))
			return
		}
		if resp != nil {
			resp.Body.Close()
		}
		time.Sleep(2 * time.Second)
	}
}

// =====================================================================
// platform helpers
// =====================================================================

func defaultInstallDir() string {
	switch runtime.GOOS {
	case "windows":
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			home, _ := os.UserHomeDir()
			base = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(base, defaultDirNameWindows)
	default:
		home, _ := os.UserHomeDir()
		return filepath.Join(home, ".local", "share", "mycelium")
	}
}

func nodeBinName() string {
	if runtime.GOOS == "windows" {
		return "mycelium-node.exe"
	}
	return "mycelium-node"
}

// isUnixExecutable returns true for the bare names of our Linux/macOS
// binaries (with or without -<os>-<arch> suffix) so cross-platform
// downloads stage correctly.
func isUnixExecutable(name string) bool {
	switch name {
	case "mycelium-node", "mycelium-tray":
		return true
	}
	for _, prefix := range []string{"mycelium-node-", "mycelium-tray-"} {
		if strings.HasPrefix(name, prefix) && !strings.HasSuffix(name, ".exe") {
			return true
		}
	}
	return false
}

// currentPlatformToken returns a substring used to detect whether a
// staged embedded binary is for the platform we're installing on.
func currentPlatformToken() string {
	return runtime.GOOS + "-" + runtime.GOARCH
}

// sanitizedExeName strips the -<os>-<arch> suffix from a staged binary
// name when we copy it to the install prefix as the canonical
// "mycelium-node.exe" or "mycelium-tray.exe" the launcher expects.
func sanitizedExeName(name string) string {
	for _, base := range []string{"mycelium-node", "mycelium-tray"} {
		ext := ""
		if runtime.GOOS == "windows" {
			ext = ".exe"
		}
		if name == base+ext {
			return name
		}
		if strings.HasPrefix(name, base+"-") {
			return base + ext
		}
	}
	return name
}

func trayBinName() string {
	if runtime.GOOS == "windows" {
		return "mycelium-tray.exe"
	}
	return "mycelium-tray"
}

// addUserPath appends dir to the user's PATH. Uses PowerShell on Windows
// (cleanest API for the persisted value); shellrc append elsewhere.
func addUserPath(dir string) error {
	if runtime.GOOS != "windows" {
		// Print the manual hint; programmatic shell-rc patching is too
		// brittle (which file? bash/zsh/fish?).
		fmt.Printf("note: add %s to your PATH manually:\n  export PATH=\"%s:$PATH\"\n", dir, dir)
		return nil
	}
	ps := fmt.Sprintf(`
$existing = [Environment]::GetEnvironmentVariable('PATH','User')
if (-not $existing) { $existing = '' }
$parts = $existing -split ';' | Where-Object { $_ -ne '' -and $_ -ne '%s' }
$newPath = (@('%s') + $parts) -join ';'
[Environment]::SetEnvironmentVariable('PATH', $newPath, 'User')
`, dir, dir)
	return exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps).Run()
}

func removeUserPath(dir string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	ps := fmt.Sprintf(`
$existing = [Environment]::GetEnvironmentVariable('PATH','User')
if (-not $existing) { exit 0 }
$parts = $existing -split ';' | Where-Object { $_ -ne '' -and $_ -ne '%s' }
[Environment]::SetEnvironmentVariable('PATH', ($parts -join ';'), 'User')
`, dir)
	return exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps).Run()
}

// createStartMenuShortcut writes a .lnk file in the user's Programs
// folder. Uses PowerShell COM since Go has no native .lnk writer.
func createStartMenuShortcut(target, name string) error {
	appdata := os.Getenv("APPDATA")
	if appdata == "" {
		return fmt.Errorf("no APPDATA env")
	}
	folder := filepath.Join(appdata, "Microsoft", "Windows", "Start Menu", "Programs", startMenuFolder)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	lnk := filepath.Join(folder, name+".lnk")
	ps := fmt.Sprintf(`
$ws = New-Object -ComObject WScript.Shell
$sc = $ws.CreateShortcut('%s')
$sc.TargetPath = '%s'
$sc.WorkingDirectory = '%s'
$sc.Description = 'Mycelium mesh tray'
$sc.Save()
`, lnk, target, filepath.Dir(target))
	return exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps).Run()
}

func removeStartMenuShortcut(name string) {
	appdata := os.Getenv("APPDATA")
	if appdata == "" {
		return
	}
	folder := filepath.Join(appdata, "Microsoft", "Windows", "Start Menu", "Programs", startMenuFolder)
	_ = os.Remove(filepath.Join(folder, name+".lnk"))
	_ = os.Remove(folder)
}

func registerScheduledTask(target string) error {
	ps := fmt.Sprintf(`
$action = New-ScheduledTaskAction -Execute '%s'
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable
$principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive
Register-ScheduledTask -TaskName '%s' -Action $action -Trigger $trigger -Settings $settings -Principal $principal -Description 'Mycelium mesh tray (auto-started at logon)' -Force | Out-Null
`, target, tasksTaskName)
	return exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps).Run()
}

// =====================================================================
// UI
// =====================================================================

// confirm shows a Yes/No dialog. On Windows uses MessageBox via
// user32.dll (no CGO). Elsewhere prints to stdout and reads stdin.
func confirm(message string) bool {
	if runtime.GOOS == "windows" {
		return messageBoxYesNo("Mycelium Setup", message)
	}
	fmt.Print(message + " [y/N]: ")
	var answer string
	_, _ = fmt.Scanln(&answer)
	return strings.HasPrefix(strings.ToLower(answer), "y")
}

func ok(message string) {
	if runtime.GOOS == "windows" {
		messageBoxOK("Mycelium Setup", message)
		return
	}
	fmt.Println(message)
}

func warn(message string) {
	fmt.Fprintln(os.Stderr, "warning: "+message)
}

func fail(message string, silent bool) {
	if runtime.GOOS == "windows" && !silent {
		messageBoxOK("Mycelium Setup error", message)
	} else {
		fmt.Fprintln(os.Stderr, "error: "+message)
	}
	os.Exit(1)
}

// =====================================================================
// Windows MessageBox via user32.dll
// =====================================================================

const (
	mbOK         = 0x00000000
	mbYesNo      = 0x00000004
	mbIconInfo   = 0x00000040
	mbIconQuest  = 0x00000020
	mbIconErr    = 0x00000010
	idYes        = 6
)

var (
	user32        = syscall.NewLazyDLL("user32.dll")
	procMessageBox = user32.NewProc("MessageBoxW")
)

func messageBoxOK(title, message string) {
	titleP, _ := syscall.UTF16PtrFromString(title)
	msgP, _ := syscall.UTF16PtrFromString(message)
	procMessageBox.Call(0,
		uintptr(unsafe.Pointer(msgP)),
		uintptr(unsafe.Pointer(titleP)),
		uintptr(mbOK|mbIconInfo))
}

func messageBoxYesNo(title, message string) bool {
	titleP, _ := syscall.UTF16PtrFromString(title)
	msgP, _ := syscall.UTF16PtrFromString(message)
	r1, _, _ := procMessageBox.Call(0,
		uintptr(unsafe.Pointer(msgP)),
		uintptr(unsafe.Pointer(titleP)),
		uintptr(mbYesNo|mbIconQuest))
	return int(r1) == idYes
}
