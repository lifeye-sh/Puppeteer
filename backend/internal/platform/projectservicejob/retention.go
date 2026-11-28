package projectservicejob

import "puppeteer/backend/internal/platform/projectrunner"

func validRetention(state string, retain int, run projectrunner.State) bool {
	if run != projectrunner.Succeeded || retain == 0 {
		return state == ""
	}
	return state == "pending" || state == "complete" || state == "deferred"
}
func versionID(v Version) string { return v.Publication.Source.AttemptID }
func protectedVersions(j journal, retain int) map[string]bool {
	keep := map[string]bool{}
	if len(j.Records) == 0 {
		return keep
	}
	last := j.Records[len(j.Records)-1]
	for _, v := range []*Version{last.Desired, last.Installed, last.Current} {
		if v != nil {
			keep[versionID(*v)] = true
		}
	}
	// Keep the immediately preceding distinct healthy publication even when the
	// configured count is one. Manual rollback can still import older artifacts.
	for i := len(j.Records) - 2; i >= 0; i-- {
		v := j.Records[i].Current
		if v != nil && (last.Current == nil || versionID(*v) != versionID(*last.Current)) {
			keep[versionID(*v)] = true
			break
		}
	}
	count := 0
	seen := map[string]bool{}
	for i := len(j.Records) - 1; i >= 0 && count < retain; i-- {
		v := j.Records[i].Desired
		if v != nil && !seen[versionID(*v)] {
			seen[versionID(*v)] = true
			keep[versionID(*v)] = true
			count++
		}
	}
	return keep
}
func (j journal) validateRetention(s Scope) error {
	if len(j.PendingPrune) > maxRecords || len(j.PrunedIDs) > maxRecords {
		return ErrInvalid
	}
	known := map[string]Version{}
	for _, r := range j.Records {
		if r.Desired != nil {
			known[versionID(*r.Desired)] = *r.Desired
		}
	}
	keep := protectedVersions(j, 0)
	seen := map[string]bool{}
	for _, id := range j.PrunedIDs {
		if !projectreleaseID(id) || known[id].Publication.Source.AttemptID != id || keep[id] || seen[id] {
			return ErrInvalid
		}
		seen[id] = true
	}
	for _, v := range j.PendingPrune {
		id := versionID(v)
		if !v.valid(s) || known[id].Definition != v.Definition || keep[id] || seen[id] {
			return ErrInvalid
		}
		seen[id] = true
	}
	return nil
}
