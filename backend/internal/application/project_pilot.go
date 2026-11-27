package application

import "strings"

// The operator may suspend project actions without rewriting role assignments.
// Every feature that was unavailable remains unavailable.
func disableProjectReleaseCapabilities(caps map[string]any) {
	features := caps["features"].(map[string]any)
	for key, value := range features {
		if !strings.HasPrefix(key, "projects.") {
			continue
		}
		feature := value.(map[string]any)
		if feature["state"] == "available" {
			feature["state"] = "unavailable"
			feature["reason"] = "项目与发布试点已由管理员停用"
		}
	}
}
