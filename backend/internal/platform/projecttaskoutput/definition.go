package projecttaskoutput

const DefinitionFormat = "nt-local-task-v1"

// Definition describes an installed task for a local operator. It contains no
// platform credentials, execution grant or deployable program bytes.
type Definition struct {
	Format         string   `json:"format"`
	PlanID         string   `json:"planId"`
	SnapshotSHA256 string   `json:"snapshotSha256"`
	TargetOS       string   `json:"targetOS"`
	TargetArch     string   `json:"targetArch"`
	Process        Command  `json:"process"`
	TaskResult     Contract `json:"taskResult"`
}

type Command struct {
	Executable         string   `json:"executable"`
	Arguments          []string `json:"arguments"`
	WorkingDirectory   string   `json:"workingDirectory"`
	RunTimeoutSeconds  int      `json:"runTimeoutSeconds"`
	StopTimeoutSeconds int      `json:"stopTimeoutSeconds"`
}
