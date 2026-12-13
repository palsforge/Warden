package main

import (
	"strconv"
	"strings"
)

// Task Scheduler gives every task it creates a 3-day run limit ("Stop the task if it runs longer
// than: 3 days"), and `schtasks /Create` has no switch to change it. Warden runs for weeks, so the
// default ended it exactly 72 hours after each boot, with no crash and nothing in its log
// (Task Scheduler reports "terminated by request"); the game kept running unwatched. These
// settings take the limit off and have Task Scheduler start Warden again if it ever fails.
const (
	taskExecutionLimit = "PT0S" // no limit
	taskRestartCount   = 999
	taskRestartEvery   = "PT1M"
)

// taskSettingsScript is the PowerShell that checks a startup task's settings and fixes them when
// needed. It prints "none" (no such task: Warden was started by hand or by another service),
// "ok" (already right) or "fixed".
func taskSettingsScript(taskName string) string {
	n := "'" + strings.ReplaceAll(taskName, "'", "''") + "'" // a PowerShell single-quoted string
	return `$ErrorActionPreference = 'Stop'
$t = Get-ScheduledTask -TaskName ` + n + ` -ErrorAction SilentlyContinue
if ($null -eq $t) { 'none'; exit 0 }
$s = $t.Settings
if ($s.ExecutionTimeLimit -eq '` + taskExecutionLimit + `' -and $s.RestartCount -ge 3) { 'ok'; exit 0 }
$s.ExecutionTimeLimit = '` + taskExecutionLimit + `'
$s.RestartCount = ` + strconv.Itoa(taskRestartCount) + `
$s.RestartInterval = '` + taskRestartEvery + `'
$s.StartWhenAvailable = $true
Set-ScheduledTask -TaskName ` + n + ` -Settings $s | Out-Null
'fixed'
`
}
