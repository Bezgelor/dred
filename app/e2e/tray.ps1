# Exercise the installed window, including the second launch that brings it back.
param([int]$AppProcess, [string]$Exe, [int]$Tray)
$ErrorActionPreference = "Stop"
Add-Type -Namespace DredTest -Name Window -MemberDefinition @'
[System.Runtime.InteropServices.DllImport("user32.dll")]
public static extern bool ShowWindowAsync(System.IntPtr handle, int command);
[System.Runtime.InteropServices.DllImport("user32.dll")]
public static extern bool IsWindowVisible(System.IntPtr handle);
[System.Runtime.InteropServices.DllImport("user32.dll")]
public static extern bool IsIconic(System.IntPtr handle);
'@
$window = (Get-Process -Id $AppProcess).MainWindowHandle
if (!$window) { throw "DRED has no main window" }
[void][DredTest.Window]::ShowWindowAsync($window, 6) # SW_MINIMIZE
Start-Sleep -Milliseconds 1500
if ($Tray) {
    if ([DredTest.Window]::IsWindowVisible($window)) { throw "DRED stayed on the taskbar" }
} elseif (![DredTest.Window]::IsWindowVisible($window) -or ![DredTest.Window]::IsIconic($window)) {
    throw "Default minimize did not leave DRED on the taskbar"
}
$second = Start-Process -FilePath $Exe -PassThru
if (!$second.WaitForExit(15000)) { throw "Second launch did not hand over to DRED" }
for ($i = 0; $i -lt 50; $i++) {
    if ([DredTest.Window]::IsWindowVisible($window) -and ![DredTest.Window]::IsIconic($window)) { exit 0 }
    Start-Sleep -Milliseconds 100
}
throw "Second launch did not restore DRED"
