package mq

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
)

// TestDeleteXnetMessagesByFilterWithWorkQueueConsumer verifies selective deletion preserves the durable consumer.
// JetStream runs in-process with memory storage and an isolated temporary metadata directory.
func TestDeleteXnetMessagesByFilterWithWorkQueueConsumer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	embedded, err := natsserver.NewServer(&natsserver.Options{
		Host:      "127.0.0.1",
		Port:      -1,
		JetStream: true,
		StoreDir:  t.TempDir(),
		NoLog:     true,
		NoSigs:    true,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		embedded.Shutdown()
		embedded.WaitForShutdown()
	})
	go embedded.Start()
	require.True(t, embedded.ReadyForConnections(5*time.Second), "embedded NATS server did not become ready")

	connection, err := nats.Connect(embedded.ClientURL(), nats.Timeout(time.Second), nats.NoReconnect())
	require.NoError(t, err)
	t.Cleanup(connection.Close)

	js, err := jetstream.New(connection)
	require.NoError(t, err)
	stream, err := js.CreateStream(ctx, jetstream.StreamConfig{
		Name:      LfsXnetMigrateGroup.StreamName,
		Subjects:  []string{LfsMigrationSubject},
		Retention: jetstream.WorkQueuePolicy,
		Storage:   jetstream.MemoryStorage,
	})
	require.NoError(t, err)
	consumer, err := stream.CreateConsumer(ctx, jetstream.ConsumerConfig{
		Name:          LfsXnetMigrateGroup.ConsumerName,
		Durable:       LfsXnetMigrateGroup.ConsumerName,
		FilterSubject: LfsMigrationSubject,
		AckPolicy:     jetstream.AckExplicitPolicy,
		MemoryStorage: true,
	})
	require.NoError(t, err)

	for _, payload := range []string{
		`{"repo_id":"target","file_sha256":"one"}`,
		`{"repo_id":"other","file_sha256":"two"}`,
	} {
		_, err = js.Publish(ctx, LfsMigrationSubject, []byte(payload))
		require.NoError(t, err)
	}

	queue := &Nats{conn: connection, js: js}
	err = queue.DeleteMessagesByFilter(LfsXnetMigrateGroup.StreamName, func(data []byte) bool {
		var message struct {
			RepoID string `json:"repo_id"`
		}
		return json.Unmarshal(data, &message) == nil && message.RepoID == "target"
	})
	require.NoError(t, err)
	info, err := stream.Info(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(1), info.State.Msgs)
	require.Equal(t, 1, info.State.Consumers)

	batch, err := consumer.Fetch(1, jetstream.FetchMaxWait(5*time.Second))
	require.NoError(t, err)
	var remaining jetstream.Msg
	for msg := range batch.Messages() {
		remaining = msg
	}
	require.NoError(t, batch.Error())
	require.NotNil(t, remaining)
	require.JSONEq(t, `{"repo_id":"other","file_sha256":"two"}`, string(remaining.Data()))
	require.NoError(t, remaining.DoubleAck(ctx))

	preserved, err := stream.Consumer(ctx, LfsXnetMigrateGroup.ConsumerName)
	require.NoError(t, err, "the existing durable consumer must remain intact")
	require.Equal(t, consumer.CachedInfo().Created, preserved.CachedInfo().Created)
	info, err = stream.Info(ctx)
	require.NoError(t, err)
	require.Zero(t, info.State.Msgs)
}
