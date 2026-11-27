package projectservicejob

import (
	"puppeteer/backend/internal/platform/projectrunner"
	"testing"
)

func TestServiceRetentionStatus(t *testing.T) {
	for _, state := range []string{"pending", "complete", "deferred"} {
		if !validRetention(state, 1, projectrunner.Succeeded) || validRetention(state, 0, projectrunner.Succeeded) || validRetention(state, 1, projectrunner.Unknown) || validRetention(state, 1, projectrunner.Failed) {
			t.Fatal(state)
		}
	}
	if validRetention("", 1, projectrunner.Succeeded) || !validRetention("", 1, projectrunner.Running) {
		t.Fatal("retention state binding")
	}
}
