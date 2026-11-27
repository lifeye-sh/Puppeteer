package projecttaskoutput

import "strconv"

type ExitCode uint32

func (c *ExitCode) UnmarshalJSON(data []byte) error {
	value, err := strconv.ParseUint(string(data), 10, 32)
	if err == nil {
		*c = ExitCode(value)
	}
	return err
}

// Contract is frozen in a release plan and evaluated against one local run.
type Contract struct {
	SuccessExitCodes []ExitCode `json:"successExitCodes"`
	RequiredFiles    []string   `json:"requiredFiles,omitempty"`
}

func (c Contract) Valid(targetOS string) bool {
	// Earlier snapshots permit differently cased parent directories when the
	// leaves differ. Keep them editable. Local collection also checks ValidNames.
	if targetOS != "linux" && targetOS != "windows" || len(c.SuccessExitCodes) == 0 || len(c.SuccessExitCodes) > 16 || !validNames(c.RequiredFiles, false) {
		return false
	}
	seen := make(map[ExitCode]bool)
	for _, code := range c.SuccessExitCodes {
		if seen[code] || targetOS == "linux" && code > 255 {
			return false
		}
		seen[code] = true
	}
	return true
}
