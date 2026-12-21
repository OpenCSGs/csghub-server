package component

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func TestGetNotificationSetting_PopupDefaults(t *testing.T) {
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)
	ctx := context.Background()
	location, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)

	db.EXPECT().GetSetting(ctx, "missing").Return(nil, nil)
	result, err := nmc.GetNotificationSetting(ctx, "missing", location)
	require.NoError(t, err)
	assert.Equal(t, types.ReminderStyleTemporary, result.ReminderStyle)
	assert.Empty(t, result.PopupMutes)

	expired := time.Now().Add(-time.Hour)
	activeUntil := time.Now().Add(time.Hour)
	db.EXPECT().GetSetting(ctx, "user").Return(&database.NotificationSetting{
		UserUUID:            "user",
		SubNotificationType: []string{"system"},
		ReminderStyle:       "",
		PopupMutes: []database.NotificationPopupMute{
			{NotificationType: "system", MuteMode: types.PopupMuteForever, MuteUntil: &expired},
			{NotificationType: "comment", MuteMode: types.PopupMuteToday, MuteUntil: &expired},
			{NotificationType: "organization", MuteMode: types.PopupMuteToday, MuteUntil: &activeUntil},
		},
	}, nil)
	result, err = nmc.GetNotificationSetting(ctx, "user", location)
	require.NoError(t, err)
	assert.Equal(t, types.ReminderStyleTemporary, result.ReminderStyle)
	require.Len(t, result.PopupMutes, 2)
	assert.Equal(t, "system", result.PopupMutes[0].NotificationType)
	assert.Nil(t, result.PopupMutes[0].MuteUntil)
	assert.Equal(t, "organization", result.PopupMutes[1].NotificationType)
}

func TestNotificationsSetting_PopupMutesDoNotReplaceOtherSettings(t *testing.T) {
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)
	ctx := context.Background()
	location, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	until := time.Now().Add(2 * time.Hour)
	commentUntil := time.Now().Add(3 * time.Hour)
	existing := &database.NotificationSetting{
		UserUUID:                   "user",
		SubNotificationType:        []string{"system", "comment"},
		EmailAddress:               "keep@example.com",
		IsEmailNotificationEnabled: true,
		MessageTTL:                 48 * time.Hour,
		IsDoNotDisturbEnabled:      true,
		DoNotDisturbStartTime:      time.Date(2000, 1, 1, 22, 0, 0, 0, time.UTC),
		DoNotDisturbEndTime:        time.Date(2000, 1, 1, 8, 0, 0, 0, time.UTC),
		ReminderStyle:              types.ReminderStylePersistent,
		PopupMutes: []database.NotificationPopupMute{
			{NotificationType: "comment", MuteMode: types.PopupMuteToday, MuteUntil: &commentUntil},
			{NotificationType: "system", MuteMode: types.PopupMuteToday, MuteUntil: &until},
		},
	}
	mutes := []types.PopupMute{{
		NotificationType: string(types.NotificationSystem),
		MuteMode:         types.PopupMuteForever,
		MuteUntil:        &until,
	}}
	req := types.UpdateNotificationReq{PopupMutes: &mutes, Timezone: "Asia/Shanghai"}

	db.EXPECT().MergeSetting(ctx, "user", mock.Anything).RunAndReturn(func(ctx context.Context, userUUID string, merge func(*database.NotificationSetting, bool) error) error {
		require.NoError(t, merge(existing, false))
		assert.Equal(t, []string{"system", "comment"}, existing.SubNotificationType)
		assert.Equal(t, "keep@example.com", existing.EmailAddress)
		assert.True(t, existing.IsEmailNotificationEnabled)
		assert.Equal(t, 48*time.Hour, existing.MessageTTL)
		assert.True(t, existing.IsDoNotDisturbEnabled)
		assert.Equal(t, time.Date(2000, 1, 1, 22, 0, 0, 0, time.UTC), existing.DoNotDisturbStartTime)
		assert.Equal(t, types.ReminderStylePersistent, existing.ReminderStyle)
		require.Len(t, existing.PopupMutes, 2)
		assert.Equal(t, "comment", existing.PopupMutes[0].NotificationType)
		assert.Equal(t, types.PopupMuteToday, existing.PopupMutes[0].MuteMode)
		assert.Equal(t, "system", existing.PopupMutes[1].NotificationType)
		assert.Equal(t, types.PopupMuteForever, existing.PopupMutes[1].MuteMode)
		assert.Nil(t, existing.PopupMutes[1].MuteUntil)
		return nil
	})

	require.NoError(t, nmc.NotificationsSetting(ctx, "user", req, location))
}

func TestNotificationsSetting_InvalidMuteIsRejectedBeforeSave(t *testing.T) {
	mode := "later"
	style := mode
	req := types.UpdateNotificationReq{ReminderStyle: &style}
	require.Error(t, req.ValidatePopupPrefs())

	mutes := []types.PopupMute{{NotificationType: "system", MuteMode: mode}}
	req = types.UpdateNotificationReq{PopupMutes: &mutes}
	require.Error(t, req.ValidatePopupPrefs())

	missingUntil := []types.PopupMute{{NotificationType: "system", MuteMode: types.PopupMuteToday}}
	req = types.UpdateNotificationReq{PopupMutes: &missingUntil}
	require.Error(t, req.ValidatePopupPrefs())
}

func TestPollNewNotifications_SkipsMutedTypesWithoutMarkingThem(t *testing.T) {
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)
	ctx := context.Background()
	userUUID := "user"
	limit := 10
	location, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)
	setting := &database.NotificationSetting{
		UserUUID:            userUUID,
		SubNotificationType: []string{"system", "comment", "organization"},
		PopupMutes: []database.NotificationPopupMute{
			{NotificationType: "system", MuteMode: types.PopupMuteForever},
			{NotificationType: "comment", MuteMode: types.PopupMuteToday, MuteUntil: &future},
			{NotificationType: "organization", MuteMode: types.PopupMuteToday, MuteUntil: &past},
		},
	}
	messages := []database.NotificationUserMessageView{
		{ID: 1, MsgUUID: "muted-system", NotificationType: "system", UserUUID: userUUID, Title: "hidden"},
		{ID: 2, MsgUUID: "open-organization", NotificationType: "organization", UserUUID: userUUID, Title: "shown"},
		{ID: 3, MsgUUID: "muted-comment", NotificationType: "comment", UserUUID: userUUID, Title: "hidden comment"},
	}

	db.EXPECT().GetSetting(ctx, userUUID).Return(setting, nil)
	db.EXPECT().GetUnNotifiedMessages(ctx, userUUID, limit, []string{"system", "comment"}).Return(messages, len(messages), nil)
	db.EXPECT().MarkAsNotified(ctx, userUUID, []string{"open-organization"}).Return(nil)

	result, err := nmc.PollNewNotifications(ctx, userUUID, limit, location)
	require.NoError(t, err)
	require.Len(t, result.Data, 1)
	assert.Equal(t, "organization", result.Data[0].NotificationType)
	assert.Equal(t, "shown", result.Data[0].Title)
}

func TestNotificationsSetting_ExplicitEmailDisableKeepsOtherSettings(t *testing.T) {
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)
	ctx := context.Background()
	location, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	existing := &database.NotificationSetting{
		UserUUID:                   "user",
		SubNotificationType:        []string{"system", "comment"},
		EmailAddress:               "keep@example.com",
		IsEmailNotificationEnabled: true,
		MessageTTL:                 48 * time.Hour,
		IsDoNotDisturbEnabled:      true,
		ReminderStyle:              types.ReminderStylePersistent,
	}
	req := notificationReq(t, `{
		"timezone": "Asia/Shanghai",
		"is_email_notification_enabled": false,
		"popup_mutes": [{"notification_type": "system", "mute_mode": "forever"}]
	}`)
	db.EXPECT().MergeSetting(ctx, "user", mock.Anything).RunAndReturn(func(ctx context.Context, userUUID string, merge func(*database.NotificationSetting, bool) error) error {
		return merge(existing, false)
	})

	require.NoError(t, nmc.NotificationsSetting(ctx, "user", req, location))
	assert.False(t, existing.IsEmailNotificationEnabled)
	assert.Equal(t, "keep@example.com", existing.EmailAddress)
	assert.Equal(t, []string{"system", "comment"}, existing.SubNotificationType)
	assert.Equal(t, 48*time.Hour, existing.MessageTTL)
	assert.True(t, existing.IsDoNotDisturbEnabled)
	assert.Equal(t, types.ReminderStylePersistent, existing.ReminderStyle)
	require.Len(t, existing.PopupMutes, 1)
	assert.Equal(t, "system", existing.PopupMutes[0].NotificationType)
	assert.Equal(t, types.PopupMuteForever, existing.PopupMutes[0].MuteMode)
}

func TestNotificationsSetting_EnableChannelUsesStoredAddress(t *testing.T) {
	setting, err := mergeNotificationSetting(t, &database.NotificationSetting{
		EmailAddress: "keep@example.com",
		PhoneNumber:  "13800000000",
	}, false, notificationReq(t, `{
		"timezone": "Asia/Shanghai",
		"is_email_notification_enabled": true,
		"is_sms_notification_enabled": true
	}`))
	require.NoError(t, err)
	assert.True(t, setting.IsEmailNotificationEnabled)
	assert.Equal(t, "keep@example.com", setting.EmailAddress)
	assert.True(t, setting.IsSMSNotificationEnabled)
	assert.Equal(t, "13800000000", setting.PhoneNumber)
}

func TestNotificationsSetting_EnableChannelWithoutAddressIsRejected(t *testing.T) {
	_, err := mergeNotificationSetting(t, &database.NotificationSetting{}, true, notificationReq(t, `{
		"timezone": "Asia/Shanghai",
		"is_email_notification_enabled": true
	}`))
	require.ErrorIs(t, err, ErrEmailAddressRequired)

	_, err = mergeNotificationSetting(t, &database.NotificationSetting{
		EmailAddress: "keep@example.com",
	}, false, notificationReq(t, `{
		"timezone": "Asia/Shanghai",
		"is_sms_notification_enabled": true
	}`))
	require.ErrorIs(t, err, ErrPhoneNumberRequired)
}

func TestNotificationsSetting_InterleavedMutesKeepBothTypes(t *testing.T) {
	final := runInterleavedSettings(t,
		notificationReq(t, `{"timezone":"Asia/Shanghai","popup_mutes":[{"notification_type":"system","mute_mode":"forever"}]}`),
		notificationReq(t, `{"timezone":"Asia/Shanghai","popup_mutes":[{"notification_type":"comment","mute_mode":"forever"}]}`),
	)
	require.Len(t, final.PopupMutes, 2)
	assert.ElementsMatch(t, []string{"system", "comment"}, []string{final.PopupMutes[0].NotificationType, final.PopupMutes[1].NotificationType})
	assert.Equal(t, "keep@example.com", final.EmailAddress)
	assert.True(t, final.IsEmailNotificationEnabled)
	assert.Equal(t, 48*time.Hour, final.MessageTTL)
}

func TestNotificationsSetting_InterleavedPopupAndFullSettingKeepBothWrites(t *testing.T) {
	full := notificationReq(t, `{
		"timezone": "Asia/Shanghai",
		"sub_notification_type": ["system"],
		"email_address": "new@example.com",
		"is_email_notification_enabled": true,
		"message_ttl": 3600000000000,
		"is_do_not_disturb_enabled": false
	}`)
	popup := notificationReq(t, `{"timezone":"Asia/Shanghai","popup_mutes":[{"notification_type":"comment","mute_mode":"forever"}]}`)
	final := runInterleavedSettings(t, full, popup)
	assert.Equal(t, "new@example.com", final.EmailAddress)
	assert.True(t, final.IsEmailNotificationEnabled)
	assert.Equal(t, []string{"system"}, final.SubNotificationType)
	assert.Equal(t, time.Duration(3600000000000), final.MessageTTL)
	assert.False(t, final.IsDoNotDisturbEnabled)
	require.Len(t, final.PopupMutes, 1)
	assert.Equal(t, "comment", final.PopupMutes[0].NotificationType)
	assert.Equal(t, types.PopupMuteForever, final.PopupMutes[0].MuteMode)
}

func notificationReq(t *testing.T, body string) types.UpdateNotificationReq {
	t.Helper()
	var req types.UpdateNotificationReq
	require.NoError(t, json.Unmarshal([]byte(body), &req))
	return req
}

func TestNotificationsSetting_EnableDoNotDisturbRequiresMergedWindow(t *testing.T) {
	quietStart := time.Date(2000, 1, 1, 22, 0, 0, 0, time.UTC)
	quietEnd := time.Date(2000, 1, 1, 8, 0, 0, 0, time.UTC)
	sameStart := time.Date(2000, 1, 1, 9, 0, 0, 0, time.UTC)

	t.Run("first enable without a window is rejected", func(t *testing.T) {
		setting, err := mergeNotificationSetting(t, &database.NotificationSetting{}, true, notificationReq(t, `{
			"timezone": "Asia/Shanghai",
			"is_do_not_disturb_enabled": true
		}`))
		require.ErrorIs(t, err, ErrInvalidDoNotDisturbPeriod)
		assert.True(t, setting.DoNotDisturbStartTime.IsZero())
		assert.True(t, setting.DoNotDisturbEndTime.IsZero())
	})

	t.Run("enable keeps an existing valid window", func(t *testing.T) {
		setting, err := mergeNotificationSetting(t, &database.NotificationSetting{
			IsDoNotDisturbEnabled: false,
			DoNotDisturbStartTime: quietStart,
			DoNotDisturbEndTime:   quietEnd,
		}, false, notificationReq(t, `{
			"timezone": "Asia/Shanghai",
			"is_do_not_disturb_enabled": true
		}`))
		require.NoError(t, err)
		assert.True(t, setting.IsDoNotDisturbEnabled)
		assert.Equal(t, quietStart, setting.DoNotDisturbStartTime)
		assert.Equal(t, quietEnd, setting.DoNotDisturbEndTime)
	})

	t.Run("enable with a merged window is accepted", func(t *testing.T) {
		req := notificationReq(t, `{
			"timezone": "Asia/Shanghai",
			"is_do_not_disturb_enabled": true,
			"do_not_disturb_start": "22:00",
			"do_not_disturb_end": "08:00"
		}`)
		req.DoNotDisturbStartTime = quietStart
		req.DoNotDisturbEndTime = quietEnd
		setting, err := mergeNotificationSetting(t, &database.NotificationSetting{}, true, req)
		require.NoError(t, err)
		assert.True(t, setting.IsDoNotDisturbEnabled)
		assert.Equal(t, quietStart, setting.DoNotDisturbStartTime)
		assert.Equal(t, quietEnd, setting.DoNotDisturbEndTime)
	})

	t.Run("equal boundaries are rejected", func(t *testing.T) {
		req := notificationReq(t, `{
			"timezone": "Asia/Shanghai",
			"is_do_not_disturb_enabled": true,
			"do_not_disturb_start": "09:00",
			"do_not_disturb_end": "09:00"
		}`)
		req.DoNotDisturbStartTime = sameStart
		req.DoNotDisturbEndTime = sameStart
		_, err := mergeNotificationSetting(t, &database.NotificationSetting{
			DoNotDisturbStartTime: quietStart,
			DoNotDisturbEndTime:   quietEnd,
		}, false, req)
		require.ErrorIs(t, err, ErrInvalidDoNotDisturbPeriod)
	})

	t.Run("rewriting an enabled window to the same boundary is rejected", func(t *testing.T) {
		req := notificationReq(t, `{
			"timezone": "Asia/Shanghai",
			"do_not_disturb_end": "22:00"
		}`)
		req.DoNotDisturbEndTime = quietStart
		_, err := mergeNotificationSetting(t, &database.NotificationSetting{
			IsDoNotDisturbEnabled: true,
			DoNotDisturbStartTime: quietStart,
			DoNotDisturbEndTime:   quietEnd,
		}, false, req)
		require.ErrorIs(t, err, ErrInvalidDoNotDisturbPeriod)
	})

	t.Run("unrelated update keeps a legacy invalid window", func(t *testing.T) {
		setting, err := mergeNotificationSetting(t, &database.NotificationSetting{
			IsDoNotDisturbEnabled: true,
			EmailAddress:          "keep@example.com",
		}, false, notificationReq(t, `{
			"timezone": "Asia/Shanghai",
			"is_email_notification_enabled": false
		}`))
		require.NoError(t, err)
		assert.True(t, setting.IsDoNotDisturbEnabled)
		assert.False(t, setting.IsEmailNotificationEnabled)
	})

	t.Run("full replacement without a window is rejected", func(t *testing.T) {
		_, err := mergeNotificationSetting(t, &database.NotificationSetting{}, true, types.UpdateNotificationReq{
			IsDoNotDisturbEnabled: true,
			Timezone:              "Asia/Shanghai",
		})
		require.ErrorIs(t, err, ErrInvalidDoNotDisturbPeriod)
	})

	t.Run("only the end time is rejected", func(t *testing.T) {
		req := notificationReq(t, `{
			"timezone": "Asia/Shanghai",
			"is_do_not_disturb_enabled": true,
			"do_not_disturb_end": "08:00"
		}`)
		req.DoNotDisturbEndTime = quietEnd
		_, err := mergeNotificationSetting(t, &database.NotificationSetting{}, true, req)
		require.ErrorIs(t, err, ErrInvalidDoNotDisturbPeriod)
	})

	t.Run("only a non-midnight start time is rejected", func(t *testing.T) {
		req := notificationReq(t, `{
			"timezone": "Asia/Shanghai",
			"is_do_not_disturb_enabled": true,
			"do_not_disturb_start": "09:00"
		}`)
		req.DoNotDisturbStartTime = sameStart
		_, err := mergeNotificationSetting(t, &database.NotificationSetting{}, true, req)
		require.ErrorIs(t, err, ErrInvalidDoNotDisturbPeriod)
	})

	t.Run("explicit midnight start with an end is accepted", func(t *testing.T) {
		midnight := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
		req := notificationReq(t, `{
			"timezone": "Asia/Shanghai",
			"is_do_not_disturb_enabled": true,
			"do_not_disturb_start": "00:00",
			"do_not_disturb_end": "08:00"
		}`)
		req.DoNotDisturbStartTime = midnight
		req.DoNotDisturbEndTime = quietEnd
		setting, err := mergeNotificationSetting(t, &database.NotificationSetting{}, true, req)
		require.NoError(t, err)
		assert.True(t, setting.IsDoNotDisturbEnabled)
		assert.Equal(t, midnight, setting.DoNotDisturbStartTime)
		assert.Equal(t, quietEnd, setting.DoNotDisturbEndTime)
	})

	t.Run("explicit midnight end with a start is accepted", func(t *testing.T) {
		midnight := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
		req := notificationReq(t, `{
			"timezone": "Asia/Shanghai",
			"is_do_not_disturb_enabled": true,
			"do_not_disturb_start": "22:00",
			"do_not_disturb_end": "00:00"
		}`)
		req.DoNotDisturbStartTime = quietStart
		req.DoNotDisturbEndTime = midnight
		setting, err := mergeNotificationSetting(t, &database.NotificationSetting{}, true, req)
		require.NoError(t, err)
		assert.True(t, setting.IsDoNotDisturbEnabled)
		assert.Equal(t, quietStart, setting.DoNotDisturbStartTime)
		assert.Equal(t, midnight, setting.DoNotDisturbEndTime)
	})

	t.Run("stored midnight start remains set when only the end is supplied", func(t *testing.T) {
		// A TIME value of 00:00 scans as year 0, which is set but not the Go zero.
		storedMidnight := time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)
		req := notificationReq(t, `{
			"timezone": "Asia/Shanghai",
			"do_not_disturb_end": "08:00"
		}`)
		req.DoNotDisturbEndTime = quietEnd
		setting, err := mergeNotificationSetting(t, &database.NotificationSetting{
			IsDoNotDisturbEnabled: true,
			DoNotDisturbStartTime: storedMidnight,
		}, false, req)
		require.NoError(t, err)
		assert.Equal(t, storedMidnight, setting.DoNotDisturbStartTime)
		assert.Equal(t, quietEnd, setting.DoNotDisturbEndTime)
	})

	t.Run("disabling does not require a window", func(t *testing.T) {
		setting, err := mergeNotificationSetting(t, &database.NotificationSetting{
			IsDoNotDisturbEnabled: true,
		}, false, notificationReq(t, `{
			"timezone": "Asia/Shanghai",
			"is_do_not_disturb_enabled": false
		}`))
		require.NoError(t, err)
		assert.False(t, setting.IsDoNotDisturbEnabled)
	})
}

func mergeNotificationSetting(t *testing.T, setting *database.NotificationSetting, isNew bool, req types.UpdateNotificationReq) (*database.NotificationSetting, error) {
	t.Helper()
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)
	ctx := context.Background()
	location, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	db.EXPECT().MergeSetting(ctx, "user", mock.Anything).RunAndReturn(func(ctx context.Context, userUUID string, merge func(*database.NotificationSetting, bool) error) error {
		return merge(setting, isNew)
	})
	err = nmc.NotificationsSetting(ctx, "user", req, location)
	return setting, err
}

// runInterleavedSettings applies two updates concurrently against one locked row.
// The store holds the row lock across read, merge, and write, so neither update
// can persist a snapshot taken before the other commit.
func runInterleavedSettings(t *testing.T, first, second types.UpdateNotificationReq) database.NotificationSetting {
	t.Helper()
	db := mockdb.NewMockNotificationStore(t)
	nmc := NewMockNotificationComponent(nil, db, nil, nil)
	ctx := context.Background()
	location, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	var mu sync.Mutex
	row := database.NotificationSetting{
		UserUUID:                   "user",
		SubNotificationType:        []string{"system", "comment"},
		EmailAddress:               "keep@example.com",
		IsEmailNotificationEnabled: true,
		MessageTTL:                 48 * time.Hour,
		IsDoNotDisturbEnabled:      true,
		ReminderStyle:              types.ReminderStylePersistent,
	}
	db.EXPECT().MergeSetting(mock.Anything, "user", mock.Anything).RunAndReturn(func(ctx context.Context, userUUID string, merge func(*database.NotificationSetting, bool) error) error {
		mu.Lock()
		defer mu.Unlock()
		current := row
		if err := merge(&current, false); err != nil {
			return err
		}
		row = current
		return nil
	}).Times(2)

	var wg sync.WaitGroup
	wg.Add(2)
	errCh := make(chan error, 2)
	go func() {
		defer wg.Done()
		errCh <- nmc.NotificationsSetting(ctx, "user", first, location)
	}()
	go func() {
		defer wg.Done()
		errCh <- nmc.NotificationsSetting(ctx, "user", second, location)
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}
	return row
}
