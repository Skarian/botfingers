package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/Skarian/botfingers/internal/mirror"
)

// setupAndroid compiles the receiver of an Android device's screen (internal/mirror/miracast.cs) with the C# compiler
// that is part of Windows, lets the video through the firewall, and has Windows start it when the user logs in.
// The scheduled task runs it as the user, without more rights than they have.
func setupAndroid(home string) error {
	dir := mirror.MiracastDir(home)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	source, script := filepath.Join(dir, "miracast.cs"), filepath.Join(dir, "setup.ps1")
	if err := os.WriteFile(source, []byte(mirror.MiracastSource), 0o644); err != nil {
		return err
	}
	step("compiling the Miracast receiver")
	net := filepath.Join(os.Getenv("WINDIR"), "Microsoft.NET", "Framework64", "v4.0.30319")
	fresh := filepath.Join(dir, "miracast.new.exe")
	args := []string{"/nologo", "/platform:x64", "/target:winexe", "/out:" + fresh}
	for _, n := range []string{"Foundation", "Graphics", "Media", "Storage", "ApplicationModel"} {
		args = append(args, "/r:"+filepath.Join(os.Getenv("WINDIR"), "System32", "WinMetadata", "Windows."+n+".winmd"))
	}
	for _, n := range []string{"System.Runtime", "System.Runtime.InteropServices.WindowsRuntime", "System.Threading.Tasks", "System.IO", "System.Runtime.InteropServices"} {
		args = append(args, "/r:"+filepath.Join(net, n+".dll"))
	}
	if err := runCmd(exec.Command(filepath.Join(net, "csc.exe"), append(args, source)...)); err != nil {
		return err
	}
	step("letting it through the firewall and starting it with Windows (Windows asks for permission)")
	if err := os.WriteFile(script, []byte(androidScript), 0o644); err != nil {
		return err
	}
	defer os.Remove(script)
	user := os.Getenv("USERDOMAIN") + `\` + os.Getenv("USERNAME")
	run := fmt.Sprintf(`$p = Start-Process powershell -Verb RunAs -Wait -PassThru -WindowStyle Hidden -ArgumentList '-NoProfile -ExecutionPolicy Bypass -File "%s" "%s"'; exit $p.ExitCode`, script, user)
	if err := runCmd(exec.Command("powershell", "-NoProfile", "-Command", run)); err != nil {
		return fmt.Errorf("the receiver was not set up (permission refused?): %w", err)
	}
	step("done. On the Android device: Quick Settings > Smart View (or Cast) > %s", mirror.Name)
	return nil
}

const androidScript = `$ErrorActionPreference = 'Stop'
$name = 'botfingers Miracast'
$dir = $PSScriptRoot
$exe = "$dir\miracast.exe"
Get-ScheduledTask $name -ErrorAction SilentlyContinue | Stop-ScheduledTask
Start-Sleep 5
# The channel of the mirroring. A phone has one radio for 2.4 GHz and one for 5 and 6 GHz. While it is on a fast Wi-Fi
# network, mirroring at 5 GHz makes that radio jump between two channels, and the picture comes late and broken. Only
# some Wi-Fi cards (MediaTek) let us choose. Not while a phone is connected: Windows' Miracast then hangs.
$band = Get-NetAdapterAdvancedProperty -RegistryKeyword WfdGOOperatingChannel -ErrorAction SilentlyContinue | Where-Object { "$($_.RegistryValue)" -ne '11' -and $_.ValidRegistryValues -contains '11' }
if ($band) { $band | Set-NetAdapterAdvancedProperty -RegistryValue 11; Start-Sleep 5 }
Move-Item "$dir\miracast.new.exe" $exe -Force
Get-NetFirewallRule -DisplayName $name -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName $name -Direction Inbound -Action Allow -Program $exe -Protocol UDP -RemoteAddress LocalSubnet | Out-Null
$action = New-ScheduledTaskAction -Execute $exe -WorkingDirectory $dir
$logon = New-ScheduledTaskTrigger -AtLogOn -User $args[0]
$user = New-ScheduledTaskPrincipal -UserId $args[0] -LogonType Interactive
# Priority: tasks run below everything else by default (7), and the video would come late
$settings = New-ScheduledTaskSettingsSet -Priority 4 -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit 0 -RestartCount 99 -RestartInterval (New-TimeSpan -Minutes 1)
Register-ScheduledTask $name -Action $action -Trigger $logon -Principal $user -Settings $settings -Force | Out-Null
Start-ScheduledTask $name
`
