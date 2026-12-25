package event

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bldmq "opencsg.com/csghub-server/builder/mq"
)

type fakeContextMQ struct {
	publishContextFn func(ctx context.Context, topic string, data []byte) error
	publishCalls     int
}

func (f *fakeContextMQ) Publish(topic string, data []byte) error {
	f.publishCalls++
	return nil
}

func (f *fakeContextMQ) PublishContext(ctx context.Context, topic string, data []byte) error {
	f.publishCalls++
	return f.publishContextFn(ctx, topic, data)
}

func (f *fakeContextMQ) Subscribe(bldmq.SubscribeParams) error                  { return nil }
func (f *fakeContextMQ) PurgeStream(string) error                               { return nil }
func (f *fakeContextMQ) DeleteMessagesByFilter(string, func([]byte) bool) error { return nil }

func TestEventPublisher_PublishMeteringEventContext_PropagatesDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	var sawDeadline bool
	mq := &fakeContextMQ{
		publishContextFn: func(gotCtx context.Context, topic string, _ []byte) error {
			require.Equal(t, bldmq.MeterDurationSendSubject, topic)
			_, sawDeadline = gotCtx.Deadline()
			<-gotCtx.Done()
			return gotCtx.Err()
		},
	}
	pub := &EventPublisher{MQ: mq}

	start := time.Now()
	err := pub.PublishMeteringEventContext(ctx, []byte("payload"))
	elapsed := time.Since(start)

	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.True(t, sawDeadline)
	require.Equal(t, 1, mq.publishCalls, "must stop retrying after deadline expires")
	require.Less(t, elapsed, 500*time.Millisecond, "must not sleep full retry backoff after context expires")
}

func TestEventPublisher_PublishMeteringEventContext_AbortsRetryWaitOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	mq := &fakeContextMQ{
		publishContextFn: func(context.Context, string, []byte) error {
			cancel()
			return errors.New("transient publish error")
		},
	}
	pub := &EventPublisher{MQ: mq}

	start := time.Now()
	err := pub.PublishMeteringEventContext(ctx, []byte("payload"))
	elapsed := time.Since(start)

	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, mq.publishCalls)
	require.Less(t, elapsed, 200*time.Millisecond)
}

func TestEventPublisher_PublishMeteringEventContext_AlreadyCanceledSkipsPublish(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	mq := &fakeContextMQ{
		publishContextFn: func(context.Context, string, []byte) error {
			t.Fatal("PublishContext should not be called when ctx is already canceled")
			return nil
		},
	}
	pub := &EventPublisher{MQ: mq}

	err := pub.PublishMeteringEventContext(ctx, []byte("payload"))
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, mq.publishCalls)
}
