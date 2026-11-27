package agent

import (
	"context"
	"os"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectiisjob"
	"puppeteer/backend/internal/platform/projectrunner"
)

func runIISFileOperation(ctx context.Context, u FileUnit, q projectrunner.FileRequest, op projectrunner.FileOperation, resolve bool) (projectrunner.FileOperationResult, error) {
	if u.IIS == nil || q.IIS == nil || u.ProjectID != q.Binding.ProjectID || u.UnitID != q.UnitID {
		return projectrunner.FileOperationResult{}, projectrunner.ErrDenied
	}
	root, e := os.OpenRoot(u.Root)
	if e != nil {
		return projectrunner.FileOperationResult{}, e
	}
	defer root.Close()
	owner := projectfilejob.Owner{ProjectID: u.ProjectID, UnitID: u.UnitID, TargetID: q.Binding.TargetID, RunnerID: q.Binding.RunnerID}
	return projectiisjob.Operate(ctx, root, owner, *u.IIS, q, op, resolve)
}
