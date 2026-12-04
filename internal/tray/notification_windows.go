//go:build windows

package tray

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
)

const windowsToastScript = `
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null

$xml = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)
$texts = $xml.GetElementsByTagName("text")
if ($texts.Length -ge 1) {
    $texts.Item(0).AppendChild($xml.CreateTextNode($env:EASYDOWNLOAD_NOTIFY_TITLE)) | Out-Null
}
if ($texts.Length -ge 2) {
    $texts.Item(1).AppendChild($xml.CreateTextNode($env:EASYDOWNLOAD_NOTIFY_MESSAGE)) | Out-Null
}
$toast = [Windows.UI.Notifications.ToastNotification]::new($xml)
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier("EasyDownload").Show($toast)
`

// showNotification displays a Windows notification using PowerShell.
// Title and message are passed via environment variables and inserted as XML
// text nodes so untrusted content can never be interpreted as PowerShell code
// or XML markup.
func showNotification(title, message string) {
	title = sanitizeNotificationEnvValue(title)
	message = sanitizeNotificationEnvValue(message)

	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", windowsToastScript)
	cmd.Env = append(os.Environ(),
		"EASYDOWNLOAD_NOTIFY_TITLE="+title,
		"EASYDOWNLOAD_NOTIFY_MESSAGE="+message,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
	}
	// Run in background, don't wait for completion
	go cmd.Run()
}

func sanitizeNotificationEnvValue(s string) string {
	return strings.ReplaceAll(s, "\x00", "")
}
