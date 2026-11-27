package projectrunner

import "puppeteer/backend/internal/platform/projectprocess"

type IISBinding struct {
	ScopeSHA256 string                `json:"scopeSha256"`
	Health      projectprocess.Health `json:"health"`
}
