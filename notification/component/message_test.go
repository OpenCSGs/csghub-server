package component

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"

	"github.com/stretchr/testify/assert"
	mockcache "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/cache"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	mockmq "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/mq"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func TestGetUnreadCount(t *testing.T) {
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)
	ctx := context.Background()
	uid := "test-uuid"

	db.EXPECT().GetUnreadCount(ctx, uid).Return(1, nil)
	count, err := nmc.GetUnreadCount(ctx, uid)
	if err != nil {
		t.Fatalf("GetUnreadCount failed: %v", err)
	}
	assert.Equal(t, int64(1), count)
}

func TestListNotifications(t *testing.T) {
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)

	ctx := context.Background()
	uid := "test-uuid"
	req := types.NotificationsRequest{
		Page:       1,
		PageSize:   10,
		UnReadOnly: false,
	}
	params := database.ListNotificationsParams{
		UserUUID:         uid,
		NotificationType: req.NotificationType,
		TitleKeyword:     req.Title,
		Page:             req.Page,
		PageSize:         req.PageSize,
		UnreadOnly:       req.UnReadOnly,
	}
	var list []database.NotificationUserMessageView
	total := 1
	db.EXPECT().ListNotificationMessages(ctx, params).Return(list, total, nil)

	_, totalRes, err := nmc.ListNotifications(ctx, uid, req)
	if err != nil {
		t.Fatalf("ListNotifications failed: %v", err)
	}
	assert.Equal(t, total, totalRes)
}

func TestMarkAsRead(t *testing.T) {
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)
	ctx := context.Background()
	uid := "test-uuid"
	req := types.BatchNotificationOperationReq{
		MarkAll: false,
		IDs:     []int64{1, 2, 3},
	}
	db.EXPECT().MarkAsRead(ctx, uid, req.IDs).Return(nil)

	err := nmc.MarkAsRead(ctx, uid, req)
	assert.NoError(t, err)
}

func TestNotificationsSetting(t *testing.T) {
	t.Run("existing setting should call UpdateSetting", func(t *testing.T) {
		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(nil, db, nil, nil)
		location, _ := time.LoadLocation("Asia/Shanghai")
		ctx := context.Background()
		uid := "test-uuid"
		req := types.UpdateNotificationReq{
			SubNotificationType:        []string{"type1", "type2"},
			EmailAddress:               "test@example.com",
			IsEmailNotificationEnabled: true,
		}
		setting := &database.NotificationSetting{
			UserUUID:                   uid,
			SubNotificationType:        []string{"oldType"},
			EmailAddress:               "old@example.com",
			IsEmailNotificationEnabled: false,
		}

		// Expectation: setting exists, so UpdateSetting will be called
		db.EXPECT().MergeSetting(ctx, uid, mock.Anything).RunAndReturn(func(ctx context.Context, userUUID string, merge func(*database.NotificationSetting, bool) error) error {
			assert.NoError(t, merge(setting, false))
			assert.Equal(t, req.SubNotificationType, setting.SubNotificationType)
			assert.Equal(t, req.EmailAddress, setting.EmailAddress)
			assert.Equal(t, req.IsEmailNotificationEnabled, setting.IsEmailNotificationEnabled)
			return nil
		})

		err := nmc.NotificationsSetting(ctx, uid, req, location)
		assert.NoError(t, err)
	})

	t.Run("new setting should call CreateSetting", func(t *testing.T) {
		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(nil, db, nil, nil)

		ctx := context.Background()
		uid := "new-uuid"
		req := types.UpdateNotificationReq{
			SubNotificationType:        []string{"type1", "type2"},
			EmailAddress:               "test@example.com",
			IsEmailNotificationEnabled: true,
		}
		location, _ := time.LoadLocation("Asia/Shanghai")

		// Expectation: no setting found, so CreateSetting will be called
		db.EXPECT().MergeSetting(ctx, uid, mock.Anything).RunAndReturn(func(ctx context.Context, userUUID string, merge func(*database.NotificationSetting, bool) error) error {
			setting := &database.NotificationSetting{UserUUID: userUUID}
			assert.NoError(t, merge(setting, true))
			assert.Equal(t, uid, setting.UserUUID)
			assert.Equal(t, req.SubNotificationType, setting.SubNotificationType)
			assert.Equal(t, req.EmailAddress, setting.EmailAddress)
			assert.Equal(t, req.IsEmailNotificationEnabled, setting.IsEmailNotificationEnabled)
			return nil
		})

		err := nmc.NotificationsSetting(ctx, uid, req, location)
		assert.NoError(t, err)
	})
}

func TestGetNotificationSetting(t *testing.T) {
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)

	ctx := context.Background()
	uid := "test-uuid"
	setting := &database.NotificationSetting{
		UserUUID:                   uid,
		SubNotificationType:        []string{"type1", "type2"},
		EmailAddress:               "test@example.com",
		IsEmailNotificationEnabled: true,
	}
	db.EXPECT().GetSetting(ctx, uid).Return(setting, nil)
	location, _ := time.LoadLocation("Asia/Shanghai")

	result, err := nmc.GetNotificationSetting(ctx, uid, location)
	if err != nil {
		t.Fatalf("GetNotificationSetting failed: %v", err)
	}
	assert.Equal(t, setting.UserUUID, result.UserUUID)
	assert.Equal(t, setting.SubNotificationType, result.SubNotificationType)
	assert.Equal(t, setting.EmailAddress, result.EmailAddress)
	assert.Equal(t, setting.IsEmailNotificationEnabled, result.IsEmailNotificationEnabled)
}

func TestPollNewNotifications(t *testing.T) {
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)

	ctx := context.Background()
	userUUID := "test-uuid"
	limit := 10

	// Mock notification setting
	setting := &database.NotificationSetting{
		UserUUID:              userUUID,
		SubNotificationType:   []string{"system", "comment"},
		IsDoNotDisturbEnabled: false,
	}

	// Mock un-notified messages
	messages := []database.NotificationUserMessageView{
		{
			ID:               1,
			MsgUUID:          "msg-uuid-1",
			NotificationType: "system",
			SenderUUID:       "sender-uuid",
			Summary:          "Test summary",
			Title:            "Test title",
			Content:          "Test content",
			ActionURL:        "https://example.com",
			Priority:         1,
			UserUUID:         userUUID,
			ReadAt:           time.Time{}, // Not read
			IsNotified:       false,       // Not notified yet
			ExpireAt:         time.Now().Add(24 * time.Hour),
		},
	}

	total := 1

	// Set up expectations
	db.EXPECT().GetSetting(ctx, userUUID).Return(setting, nil)
	db.EXPECT().GetUnNotifiedMessages(ctx, userUUID, limit, []string(nil)).Return(messages, total, nil)
	db.EXPECT().MarkAsNotified(ctx, userUUID, []string{"msg-uuid-1"}).Return(nil)

	// Execute the function
	location, _ := time.LoadLocation("Asia/Shanghai")
	result, err := nmc.PollNewNotifications(ctx, userUUID, limit, location)

	// Assertions
	assert.NoError(t, err)
	assert.NotNil(t, result)
	assert.Len(t, result.Data, 1)
	assert.Equal(t, "system", result.Data[0].NotificationType)
	assert.Equal(t, "Test title", result.Data[0].Title)
	assert.Equal(t, "Test summary", result.Data[0].Summary)
	assert.Equal(t, "Test content", result.Data[0].Content)
	assert.Equal(t, "https://example.com", result.Data[0].ClickActionURL)
	assert.False(t, result.Data[0].IsRead)
}

func TestPollNewNotifications_DoNotDisturbEnabled(t *testing.T) {
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)

	ctx := context.Background()
	userUUID := "test-uuid"
	limit := 10

	location, err := time.LoadLocation("Asia/Shanghai")
	assert.NoError(t, err)
	localNow := time.Now().In(location)
	quietStart := localNow.Add(-time.Hour)
	quietEnd := localNow.Add(time.Hour)

	// Mock notification setting with do-not-disturb covering the current minute.
	setting := &database.NotificationSetting{
		UserUUID:              userUUID,
		SubNotificationType:   []string{"system", "comment"},
		IsDoNotDisturbEnabled: true,
		DoNotDisturbStartTime: time.Date(2000, 1, 1, quietStart.Hour(), quietStart.Minute(), 0, 0, time.UTC),
		DoNotDisturbEndTime:   time.Date(2000, 1, 1, quietEnd.Hour(), quietEnd.Minute(), 0, 0, time.UTC),
	}

	// Mock un-notified messages
	messages := []database.NotificationUserMessageView{
		{
			ID:               1,
			MsgUUID:          "msg-uuid-1",
			NotificationType: "system",
			SenderUUID:       "sender-uuid",
			Summary:          "Test summary",
			Title:            "Test title",
			Content:          "Test content",
			ActionURL:        "https://example.com",
			Priority:         1,
			UserUUID:         userUUID,
			ReadAt:           time.Time{},
			IsNotified:       false,
			ExpireAt:         time.Now().Add(24 * time.Hour),
		},
	}

	total := 1

	// Quiet hours suppress the popup without consuming the message.
	db.EXPECT().GetSetting(ctx, userUUID).Return(setting, nil)
	db.EXPECT().GetUnNotifiedMessages(ctx, userUUID, limit, []string(nil)).Return(messages, total, nil)

	result, err := nmc.PollNewNotifications(ctx, userUUID, limit, location)

	assert.NoError(t, err)
	assert.NotNil(t, result)
	assert.Empty(t, result.Data)
}

func TestPollNewNotifications_NoSetting(t *testing.T) {
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)

	ctx := context.Background()
	userUUID := "test-uuid"
	limit := 10

	// Mock un-notified messages
	messages := []database.NotificationUserMessageView{
		{
			ID:               1,
			MsgUUID:          "msg-uuid-1",
			NotificationType: "system",
			SenderUUID:       "sender-uuid",
			Summary:          "Test summary",
			Title:            "Test title",
			Content:          "Test content",
			ActionURL:        "https://example.com",
			Priority:         1,
			UserUUID:         userUUID,
			ReadAt:           time.Time{},
			IsNotified:       false,
			ExpireAt:         time.Now().Add(24 * time.Hour),
		},
	}

	total := 1

	// Set up expectations - no setting found
	db.EXPECT().GetSetting(ctx, userUUID).Return(nil, nil)
	db.EXPECT().GetUnNotifiedMessages(ctx, userUUID, limit, []string(nil)).Return(messages, total, nil)
	db.EXPECT().MarkAsNotified(ctx, userUUID, []string{"msg-uuid-1"}).Return(nil)

	// Execute the function
	location, _ := time.LoadLocation("Asia/Shanghai")
	result, err := nmc.PollNewNotifications(ctx, userUUID, limit, location)

	// Assertions
	assert.NoError(t, err)
	assert.NotNil(t, result)
	assert.Len(t, result.Data, 1)
	// Without settings, all notifications should be returned
	assert.Equal(t, "system", result.Data[0].NotificationType)
}

func TestPollNewNotifications_EmptyMessages(t *testing.T) {
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)

	ctx := context.Background()
	userUUID := "test-uuid"
	limit := 10

	// Mock notification setting
	setting := &database.NotificationSetting{
		UserUUID:              userUUID,
		SubNotificationType:   []string{"system", "comment"},
		IsDoNotDisturbEnabled: false,
	}

	// Mock empty messages
	var messages []database.NotificationUserMessageView
	total := 0

	// Set up expectations
	db.EXPECT().GetSetting(ctx, userUUID).Return(setting, nil)
	db.EXPECT().GetUnNotifiedMessages(ctx, userUUID, limit, []string(nil)).Return(messages, total, nil)

	location, _ := time.LoadLocation("Asia/Shanghai")
	result, err := nmc.PollNewNotifications(ctx, userUUID, limit, location)
	assert.NoError(t, err)
	assert.NotNil(t, result)
	assert.Len(t, result.Data, 0)
	// Should have longer poll time when no messages
	assert.True(t, result.NextPollTime.After(time.Now().Add(30*time.Second)))
}

func TestMarkAsUnread(t *testing.T) {
	t.Run("mark as unread", func(t *testing.T) {
		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(nil, db, nil, nil)

		ctx := context.Background()
		uid := "test-uuid"
		req := types.BatchNotificationOperationReq{
			MarkAll: false,
			IDs:     []int64{1, 2, 3},
		}
		db.EXPECT().MarkAsUnread(ctx, uid, req.IDs).Return(nil)

		err := nmc.MarkAsUnread(ctx, uid, req)
		assert.NoError(t, err)
	})

	t.Run("mark all as unread", func(t *testing.T) {
		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(nil, db, nil, nil)

		ctx := context.Background()
		uid := "test-uuid"
		req := types.BatchNotificationOperationReq{
			MarkAll: true,
		}
		db.EXPECT().MarkAllAsUnread(ctx, uid).Return(nil)

		err := nmc.MarkAsUnread(ctx, uid, req)
		assert.NoError(t, err)
	})
}

func TestDeleteNotifications(t *testing.T) {
	t.Run("delete notifications", func(t *testing.T) {
		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(nil, db, nil, nil)

		ctx := context.Background()
		uid := "test-uuid"
		req := types.BatchNotificationOperationReq{
			MarkAll: false,
			IDs:     []int64{1, 2, 3},
		}
		db.EXPECT().DeleteNotifications(ctx, uid, req.IDs).Return(nil)

		err := nmc.DeleteNotifications(ctx, uid, req)
		assert.NoError(t, err)
	})

	t.Run("delete all notifications", func(t *testing.T) {
		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(nil, db, nil, nil)

		ctx := context.Background()
		uid := "test-uuid"
		req := types.BatchNotificationOperationReq{
			MarkAll: true,
		}
		db.EXPECT().DeleteAllNotifications(ctx, uid).Return(nil)

		err := nmc.DeleteNotifications(ctx, uid, req)
		assert.NoError(t, err)
	})
}

func TestPublishMessage(t *testing.T) {
	t.Run("successful publish high priority message", func(t *testing.T) {
		config := &config.Config{}
		config.Notification.DeduplicateWindow = 1

		mq := mockmq.NewMockMessageQueue(t)
		mq.EXPECT().PublishHighPriorityMsg(mock.Anything).RunAndReturn(func(msg types.ScenarioMessage) error {
			return nil
		})

		cache := mockcache.NewMockRedisClient(t)
		cache.EXPECT().SetNX(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(true, nil)

		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(config, db, mq, cache)

		ctx := context.Background()
		msg := types.ScenarioMessage{
			Scenario:   types.MessageScenarioInternalNotification,
			Parameters: `{"title":"test","content":"test content"}`,
			Priority:   types.MessagePriorityHigh,
		}
		err := nmc.PublishMessage(ctx, msg)
		assert.NoError(t, err)
	})

	t.Run("successful publish normal priority message", func(t *testing.T) {
		config := &config.Config{}
		config.Notification.DeduplicateWindow = 1

		mq := mockmq.NewMockMessageQueue(t)
		mq.EXPECT().PublishNormalPriorityMsg(mock.Anything).RunAndReturn(func(msg types.ScenarioMessage) error {
			return nil
		})

		cache := mockcache.NewMockRedisClient(t)
		cache.EXPECT().SetNX(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(true, nil)

		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(config, db, mq, cache)

		ctx := context.Background()
		msg := types.ScenarioMessage{
			Scenario:   types.MessageScenarioInternalNotification,
			Parameters: `{"title":"test","content":"test content"}`,
			Priority:   types.MessagePriorityNormal,
		}
		err := nmc.PublishMessage(ctx, msg)
		assert.NoError(t, err)
	})

	t.Run("duplicate message should not publish", func(t *testing.T) {
		config := &config.Config{}
		config.Notification.DeduplicateWindow = 1

		mq := mockmq.NewMockMessageQueue(t)

		cache := mockcache.NewMockRedisClient(t)
		cache.EXPECT().SetNX(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(false, nil)

		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(config, db, mq, cache)

		ctx := context.Background()
		msg := types.ScenarioMessage{
			Scenario:   types.MessageScenarioInternalNotification,
			Parameters: `{"title":"test","content":"test content"}`,
			Priority:   types.MessagePriorityHigh,
		}
		err := nmc.PublishMessage(ctx, msg)
		assert.NoError(t, err) // Should not error, just not publish
	})

	t.Run("deduplication error should return error", func(t *testing.T) {
		config := &config.Config{}
		config.Notification.DeduplicateWindow = 1

		mq := mockmq.NewMockMessageQueue(t)

		cache := mockcache.NewMockRedisClient(t)
		cache.EXPECT().SetNX(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(false, errors.New("redis error"))

		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(config, db, mq, cache)

		ctx := context.Background()
		msg := types.ScenarioMessage{
			Scenario:   types.MessageScenarioInternalNotification,
			Parameters: `{"title":"test","content":"test content"}`,
			Priority:   types.MessagePriorityHigh,
		}
		err := nmc.PublishMessage(ctx, msg)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to check message deduplication")
	})

	t.Run("unsupported priority should return error", func(t *testing.T) {
		config := &config.Config{}
		config.Notification.DeduplicateWindow = 1

		mq := mockmq.NewMockMessageQueue(t)

		var claimedKey, claimedToken string
		cache := mockcache.NewMockRedisClient(t)
		cache.EXPECT().SetNX(mock.Anything, mock.Anything, mock.Anything, mock.Anything).RunAndReturn(
			func(_ context.Context, key, val string, _ time.Duration) (bool, error) {
				claimedKey, claimedToken = key, val
				return true, nil
			},
		).Once()
		cache.EXPECT().RunScript(mock.Anything, releaseDedupKeyScript, mock.Anything, mock.Anything).RunAndReturn(
			func(_ context.Context, _ string, keys []string, args ...any) (any, error) {
				assert.Equal(t, []string{claimedKey}, keys)
				assert.Equal(t, []any{claimedToken}, args)
				return int64(1), nil
			},
		).Once()

		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(config, db, mq, cache)

		ctx := context.Background()
		msg := types.ScenarioMessage{
			Scenario:   types.MessageScenarioInternalNotification,
			Parameters: `{"title":"test","content":"test content"}`,
			Priority:   "invalid-priority",
		}
		err := nmc.PublishMessage(ctx, msg)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported priority")
		assert.NotEmpty(t, claimedToken)
	})

	t.Run("queue publish error should return error and release deduplication key", func(t *testing.T) {
		config := &config.Config{}
		config.Notification.DeduplicateWindow = 1

		mq := mockmq.NewMockMessageQueue(t)
		mq.EXPECT().PublishHighPriorityMsg(mock.Anything).RunAndReturn(func(msg types.ScenarioMessage) error {
			return errors.New("queue error")
		}).Once()

		var claimedKey, claimedToken string
		cache := mockcache.NewMockRedisClient(t)
		cache.EXPECT().SetNX(mock.Anything, mock.Anything, mock.Anything, mock.Anything).RunAndReturn(
			func(_ context.Context, key, val string, _ time.Duration) (bool, error) {
				claimedKey, claimedToken = key, val
				return true, nil
			},
		).Once()
		cache.EXPECT().RunScript(mock.Anything, releaseDedupKeyScript, mock.Anything, mock.Anything).RunAndReturn(
			func(_ context.Context, _ string, keys []string, args ...any) (any, error) {
				assert.Equal(t, []string{claimedKey}, keys)
				assert.Equal(t, []any{claimedToken}, args)
				return int64(1), nil
			},
		).Once()

		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(config, db, mq, cache)

		ctx := context.Background()
		msg := types.ScenarioMessage{
			Scenario:   types.MessageScenarioInternalNotification,
			Parameters: `{"title":"test","content":"test content"}`,
			Priority:   types.MessagePriorityHigh,
		}
		err := nmc.PublishMessage(ctx, msg)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to publish message to high priority queue")
		assert.NotEmpty(t, claimedToken)
	})

	t.Run("retries same message and enqueues after initial queue publish failure", func(t *testing.T) {
		config := &config.Config{}
		config.Notification.DeduplicateWindow = 60

		publishAttempts := 0
		mq := mockmq.NewMockMessageQueue(t)
		mq.EXPECT().PublishHighPriorityMsg(mock.Anything).RunAndReturn(func(msg types.ScenarioMessage) error {
			publishAttempts++
			if publishAttempts == 1 {
				return errors.New("transient nats publish failure")
			}
			return nil
		}).Twice()

		seenKeys := map[string]string{}
		cache := mockcache.NewMockRedisClient(t)
		cache.EXPECT().SetNX(mock.Anything, mock.Anything, mock.Anything, mock.Anything).RunAndReturn(
			func(_ context.Context, key string, val string, _ time.Duration) (bool, error) {
				if _, exists := seenKeys[key]; exists {
					return false, nil
				}
				seenKeys[key] = val
				return true, nil
			},
		).Times(3)
		cache.EXPECT().RunScript(mock.Anything, releaseDedupKeyScript, mock.Anything, mock.Anything).RunAndReturn(
			func(_ context.Context, _ string, keys []string, args ...any) (any, error) {
				if len(keys) == 1 && len(args) == 1 && seenKeys[keys[0]] == args[0] {
					delete(seenKeys, keys[0])
					return int64(1), nil
				}
				return int64(0), nil
			},
		).Once()

		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(config, db, mq, cache)

		ctx := context.Background()
		msg := types.ScenarioMessage{
			Scenario:   types.MessageScenarioLowBalance,
			Parameters: `{"msg_uuid":"retry-msg-1","user_uuids":["u-1"]}`,
			Priority:   types.MessagePriorityHigh,
		}

		// 1st attempt fails to publish to queue -> dedup key must be released.
		err := nmc.PublishMessage(ctx, msg)
		assert.Error(t, err)
		assert.Equal(t, 1, publishAttempts)

		// 2nd attempt with identical message succeeds and actually publishes to queue.
		err = nmc.PublishMessage(ctx, msg)
		assert.NoError(t, err)
		assert.Equal(t, 2, publishAttempts)

		// 3rd attempt after successful enqueue is deduplicated without publishing again.
		err = nmc.PublishMessage(ctx, msg)
		assert.NoError(t, err)
		assert.Equal(t, 2, publishAttempts)
	})

	t.Run("slow failed publish does not delete newer deduplication claim after expiry", func(t *testing.T) {
		config := &config.Config{}
		config.Notification.DeduplicateWindow = 5

		seenKeys := map[string]string{}
		var claimedKey string
		cache := mockcache.NewMockRedisClient(t)
		cache.EXPECT().SetNX(mock.Anything, mock.Anything, mock.Anything, mock.Anything).RunAndReturn(
			func(_ context.Context, key string, val string, _ time.Duration) (bool, error) {
				claimedKey = key
				if _, exists := seenKeys[key]; exists {
					return false, nil
				}
				seenKeys[key] = val
				return true, nil
			},
		).Times(3)
		cache.EXPECT().RunScript(mock.Anything, releaseDedupKeyScript, mock.Anything, mock.Anything).RunAndReturn(
			func(_ context.Context, _ string, keys []string, args ...any) (any, error) {
				if len(keys) == 1 && len(args) == 1 && seenKeys[keys[0]] == args[0] {
					delete(seenKeys, keys[0])
					return int64(1), nil
				}
				return int64(0), nil
			},
		).Once()

		db := mockdb.NewMockNotificationStore(t)
		mq := mockmq.NewMockMessageQueue(t)
		nmc := NewMockNotificationComponent(config, db, mq, cache)

		ctx := context.Background()
		msg := types.ScenarioMessage{
			Scenario:   types.MessageScenarioLowBalance,
			Parameters: `{"msg_uuid":"slow-retry-msg","user_uuids":["u-1"]}`,
			Priority:   types.MessagePriorityHigh,
		}

		publishCalls := 0
		var secondClaimToken string
		mq.EXPECT().PublishHighPriorityMsg(mock.Anything).RunAndReturn(func(published types.ScenarioMessage) error {
			publishCalls++
			if publishCalls == 1 {
				// Simulate the 5s deduplication key expiring while the first publish is still blocked,
				// followed by a second attempt claiming the same key and succeeding.
				delete(seenKeys, claimedKey)
				err2 := nmc.PublishMessage(ctx, msg)
				assert.NoError(t, err2)
				secondClaimToken = seenKeys[claimedKey]
				assert.NotEmpty(t, secondClaimToken)
				assert.NotEqual(t, published.MsgUUID, secondClaimToken)
				return errors.New("slow publish timeout")
			}
			return nil
		}).Twice()

		// 1st slow publish fails after 2nd publish already claimed the key and succeeded.
		err := nmc.PublishMessage(ctx, msg)
		assert.Error(t, err)
		assert.Equal(t, 2, publishCalls)
		// 2nd publish's claim token must still be present in Redis.
		assert.Equal(t, secondClaimToken, seenKeys[claimedKey])

		// 3rd retry of the same message must still be deduplicated.
		err = nmc.PublishMessage(ctx, msg)
		assert.NoError(t, err)
		assert.Equal(t, 2, publishCalls)
	})
}

func TestDeDuplicateMessageLogic(t *testing.T) {
	t.Run("different messages should have different hash keys", func(t *testing.T) {
		config := &config.Config{}
		config.Notification.DeduplicateWindow = 1

		mq := mockmq.NewMockMessageQueue(t)
		mq.EXPECT().PublishHighPriorityMsg(mock.Anything).RunAndReturn(func(msg types.ScenarioMessage) error {
			return nil
		}).Times(2)

		cache := mockcache.NewMockRedisClient(t)
		cache.EXPECT().SetNX(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(true, nil).Times(2)

		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(config, db, mq, cache)

		ctx := context.Background()
		msg1 := types.ScenarioMessage{
			Scenario:   types.MessageScenarioInternalNotification,
			Parameters: `{"title":"test1","content":"test content 1"}`,
			Priority:   types.MessagePriorityHigh,
		}
		msg2 := types.ScenarioMessage{
			Scenario:   types.MessageScenarioInternalNotification,
			Parameters: `{"title":"test2","content":"test content 2"}`,
			Priority:   types.MessagePriorityHigh,
		}

		err1 := nmc.PublishMessage(ctx, msg1)
		err2 := nmc.PublishMessage(ctx, msg2)

		assert.NoError(t, err1)
		assert.NoError(t, err2)
	})

	t.Run("same message should be detected as duplicate", func(t *testing.T) {
		config := &config.Config{}
		config.Notification.DeduplicateWindow = 1

		mq := mockmq.NewMockMessageQueue(t)
		mq.EXPECT().PublishHighPriorityMsg(mock.Anything).RunAndReturn(func(msg types.ScenarioMessage) error {
			return nil
		}).Once()

		cache := mockcache.NewMockRedisClient(t)
		cache.EXPECT().SetNX(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(true, nil).Once()
		cache.EXPECT().SetNX(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(false, nil).Once()

		db := mockdb.NewMockNotificationStore(t)
		nmc := NewMockNotificationComponent(config, db, mq, cache)

		ctx := context.Background()
		msg := types.ScenarioMessage{
			Scenario:   types.MessageScenarioInternalNotification,
			Parameters: `{"title":"test","content":"test content"}`,
			Priority:   types.MessagePriorityHigh,
		}

		err1 := nmc.PublishMessage(ctx, msg)
		err2 := nmc.PublishMessage(ctx, msg)

		assert.NoError(t, err1)
		assert.NoError(t, err2)
	})
}
