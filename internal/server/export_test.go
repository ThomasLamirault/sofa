package server

import (
	"context"

	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
)

// ExecuteStageRunWithHeartbeat exposes executeStageRun with an injectable heartbeat for tests.
func (s *Server) ExecuteStageRunWithHeartbeat(ctx context.Context, in orchestrator.RunStageInput, hb func(context.Context, any)) (orchestrator.RunStageResult, error) {
	return s.executeStageRun(ctx, in, hb)
}
