package hostservice

import (
	"path/filepath"
	"strings"
)

const (
	instanceLabelSeparator   = " · "
	notificationKernelPrefix = "kernel "
)

// InstanceLabel returns a human-readable kernel identity for one project root.
// The label combines the directory name with the stable root_id so two running
// kernels cannot produce the same failure notification text.
func InstanceLabel(projectRoot string) string {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return ""
	}
	abs, err := filepath.Abs(root)
	if err != nil || strings.TrimSpace(abs) == "" {
		abs = filepath.Clean(root)
	}
	return filepath.Base(abs) + instanceLabelSeparator + RootID(abs)
}

// QualifyNotificationText prefixes a notification title and body with the kernel
// identity for projectRoot. An empty root leaves the original text unchanged.
func QualifyNotificationText(projectRoot, title, body string) (string, string) {
	label := InstanceLabel(projectRoot)
	if label == "" {
		return title, body
	}
	if title != "" && !strings.Contains(title, label) {
		title = label + instanceLabelSeparator + title
	}
	kernelLine := notificationKernelPrefix + label
	switch {
	case body == "":
		body = kernelLine
	case !strings.Contains(body, label):
		body = body + "\n" + kernelLine
	}
	return title, body
}
