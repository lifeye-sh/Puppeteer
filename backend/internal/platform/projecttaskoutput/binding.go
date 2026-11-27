package projecttaskoutput

import "encoding/json"

type BindingPacket struct {
	ID         string          `json:"id"`
	Token      string          `json:"token"`
	Owner      string          `json:"owner"`
	Definition json.RawMessage `json:"definition"`
}
type Poll struct {
	Mode             string `json:"mode"`
	PlanID           string `json:"planId"`
	SnapshotSHA256   string `json:"snapshotSha256"`
	DefinitionSHA256 string `json:"definitionSha256"`
}
type Assignment struct {
	Action string `json:"action"`
	RunID  string `json:"runId,omitempty"`
}
