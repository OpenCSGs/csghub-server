package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// Historical data snapshot: later changes to runtime defaults must not alter it.
const initialAutoRoutingMetadata = `{"auto_routing":{"default_profile":"balanced","profiles":[{"id":"economy","name":"Economy","weights":{"quality":3,"money":5,"ttft":1,"tpot":1}},{"id":"balanced","name":"Balanced","weights":{"quality":6,"money":2,"ttft":1,"tpot":1}},{"id":"quality","name":"Quality","weights":{"quality":9,"money":1,"ttft":0,"tpot":0}}]},"tasks":["text-generation"],"display_name":"Auto"}`

func init() {
	Migrations.MustRegister(seedAutoRoutingConfig, rollbackAutoRoutingConfig)
}

// Run the data migration after every Gateway reader supports control records.
func seedAutoRoutingConfig(ctx context.Context, db *bun.DB) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO llm_configs (model_name,api_endpoint,auth_header,type,enabled,access_policy,metadata,created_at,updated_at)
 VALUES ('auto','','',16,true,'public',?::jsonb,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)
 ON CONFLICT (model_name) DO NOTHING`, initialAutoRoutingMetadata)
		if err != nil {
			return err
		}
		var marked bool
		err = tx.NewRaw(`SELECT COALESCE(jsonb_exists(metadata,'auto_routing'),false) FROM llm_configs WHERE model_name='auto' FOR UPDATE`).Scan(ctx, &marked)
		if err != nil {
			return err
		}
		if !marked {
			return fmt.Errorf("cannot initialize auto routing: existing physical model named auto; rename it before rerunning migrations")
		}
		var count int
		err = tx.NewRaw(`SELECT count(*) FROM ai_gateway_upstreams u JOIN llm_configs l ON l.id=u.llm_config_id WHERE l.model_name='auto'`).Scan(ctx, &count)
		if err != nil {
			return err
		}
		if count != 0 {
			return fmt.Errorf("auto routing configuration cannot have upstreams; remove them before rerunning migrations")
		}
		return nil
	})
}

func rollbackAutoRoutingConfig(ctx context.Context, db *bun.DB) error {
	// Retain administrator edits and real models; remove only an untouched seed.
	_, err := db.ExecContext(ctx, `DELETE FROM llm_configs l WHERE l.model_name='auto' AND l.type=16 AND l.enabled AND l.access_policy='public'
 AND l.metadata=?::jsonb AND NOT EXISTS (SELECT 1 FROM ai_gateway_upstreams u WHERE u.llm_config_id=l.id)`, initialAutoRoutingMetadata)
	return err
}
