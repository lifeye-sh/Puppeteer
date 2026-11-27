//go:build linux

package projectservicejob

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestServiceLogsTrustedJournalFields(t *testing.T) {
	invocation := strings.Repeat("a", 32)
	row := map[string]any{"_SYSTEMD_UNIT": "owned.service", "_SYSTEMD_INVOCATION_ID": invocation, "_UID": "65534", "__REALTIME_TIMESTAMP": "1700000000000000", "MESSAGE": "visible"}
	raw, _ := json.Marshal(row)
	text, count, e := parseJournal(raw, "owned.service", invocation, 65534)
	if e != nil || count != 1 || !strings.Contains(text, "visible") {
		t.Fatal(count, e)
	}
	for _, field := range []string{"_SYSTEMD_UNIT", "_SYSTEMD_INVOCATION_ID", "_UID"} {
		old := row[field]
		row[field] = "other"
		raw, _ = json.Marshal(row)
		if _, _, e = parseJournal(raw, "owned.service", invocation, 65534); e == nil {
			t.Fatal(field)
		}
		row[field] = old
	}
	row["MESSAGE"] = []int{83, 69, 67, 82, 69, 84}
	raw, _ = json.Marshal(row)
	text, _, e = parseJournal(raw, "owned.service", invocation, 65534)
	if e != nil || strings.Contains(text, "SECRET") || !strings.Contains(text, "withheld") {
		t.Fatal(e)
	}
}
