package mirror

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
	"opencsg.com/csghub-server/builder/moderationpolicy"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/mirror/admission"
)

func init() {
	// add subcommands here
	Cmd.AddCommand(createMirrorRepoFromFile)
	Cmd.AddCommand(lfsSyncCmd)
	Cmd.AddCommand(repoSyncCmd)
}

var Cmd = &cobra.Command{
	Use:   "mirror",
	Short: "entry point for mirror jobs",
	Run: func(cmd *cobra.Command, args []string) {
		_ = cmd.Help()
	},
}

func startMirrorModeration(ctx context.Context, cfg *config.Config) (context.CancelFunc, error) {
	if !admission.Enabled {
		return func() {}, nil
	}
	policyCtx, stop := context.WithCancel(ctx)
	if err := moderationpolicy.StartClient(policyCtx, cfg); err != nil {
		stop()
		return nil, fmt.Errorf("initialize mirror moderation policy: %w", err)
	}
	return stop, nil
}
