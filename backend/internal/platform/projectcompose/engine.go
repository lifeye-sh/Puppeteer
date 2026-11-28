package projectcompose

import "context"

// EngineCommand runs structured Docker CLI arguments with the same bounded output,
// isolated environment and locally configured endpoint as Compose operations.
func (c Client) EngineCommand(ctx context.Context, args ...string) ([]byte, error) {
	return c.command(ctx, nil, args...)
}
