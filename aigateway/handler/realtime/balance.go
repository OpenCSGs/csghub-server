package realtime

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/gorilla/websocket"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/common/errorx"
)

const (
	closeInsufficientBalance = 4002
	balanceCheckTimeout      = 2 * time.Second
	outputDrainIdle          = time.Second
	outputDrainLimit         = 5 * time.Second
)

type balanceFailure struct {
	closeCode int
	code      string
	message   string
}

func balanceFailureFor(err error) balanceFailure {
	if errors.Is(err, errorx.ErrInsufficientBalance) {
		return balanceFailure{
			closeCode: closeInsufficientBalance, code: types.ErrCodeInsufficientBalance,
			message: "Insufficient balance for realtime usage",
		}
	}
	return balanceFailure{
		closeCode: websocket.CloseInternalServerErr, code: "balance_check_unavailable",
		message: "Realtime balance verification is temporarily unavailable",
	}
}

func (b sessionBilling) verifyBalance(ctx context.Context) error {
	if b.checkBalance == nil {
		return nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, balanceCheckTimeout)
	defer cancel()
	err := b.checkBalance(checkCtx, b.nsUUID, b.model)
	if err != nil && !errors.Is(err, errorx.ErrInsufficientBalance) && ctx.Err() == nil {
		slog.WarnContext(ctx, "realtime balance verification failed", "error", err)
	}
	return err
}

// drainOutput gives the upstream pump time to forward output from previously
// accepted messages. It runs only after denial, with a hard limit even if the
// upstream keeps sending events.
func (s *session) drainOutput(ctx context.Context) {
	limit := time.NewTimer(outputDrainLimit)
	defer limit.Stop()
	idle := time.NewTimer(outputDrainIdle)
	defer idle.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-limit.C:
			return
		case <-idle.C:
			if !s.writingOutput.Load() {
				return
			}
			idle.Reset(outputDrainIdle)
		case <-s.outputActivity:
			idle.Reset(outputDrainIdle)
		}
	}
}
