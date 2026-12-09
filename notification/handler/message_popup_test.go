package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/notification/component"

	mc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/notification/component"
)

func TestUpdateNotificationSetting_PopupMutesOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	nmc := mc.NewMockNotificationComponent(t)
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	until := time.Date(2026, 12, 2, 15, 59, 59, int(time.Millisecond*999), time.UTC)
	body := map[string]any{
		"timezone": "Asia/Shanghai",
		"popup_mutes": []map[string]any{
			{
				"notification_type": "system",
				"mute_mode":         types.PopupMuteToday,
				"mute_until":        until,
			},
		},
	}
	nmc.EXPECT().NotificationsSetting(
		mock.MatchedBy(isOrdinaryNotificationUserContext),
		"test",
		mock.MatchedBy(func(req types.UpdateNotificationReq) bool {
			return req.UpdatesPopupPrefsOnly() &&
				req.PopupMutes != nil &&
				len(*req.PopupMutes) == 1 &&
				(*req.PopupMutes)[0].NotificationType == "system" &&
				(*req.PopupMutes)[0].MuteMode == types.PopupMuteToday &&
				req.DoNotDisturbStartTime.IsZero() &&
				req.SubNotificationType == nil
		}),
		location,
	).Return(nil)

	handler := NewNotifierMessageHandlerWithMock(nmc)
	w := httptest.NewRecorder()
	payload, _ := json.Marshal(body)
	reqObj, _ := http.NewRequest(http.MethodPut, "/notifications/setting", bytes.NewBuffer(payload))
	reqObj.Header.Set("Content-Type", "application/json")
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = reqObj
	httpbase.SetCurrentUserUUID(ctx, "test")
	handler.UpdateNotificationSetting(ctx)
	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d body %s", w.Code, w.Body.String())
	}
}

func TestUpdateNotificationSetting_InvalidPopupPrefs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	nmc := mc.NewMockNotificationComponent(t)
	handler := NewNotifierMessageHandlerWithMock(nmc)
	body := map[string]any{
		"timezone":       "Asia/Shanghai",
		"reminder_style": "later",
		"popup_mutes": []map[string]any{
			{"notification_type": "system", "mute_mode": "later"},
		},
	}
	w := httptest.NewRecorder()
	payload, _ := json.Marshal(body)
	reqObj, _ := http.NewRequest(http.MethodPut, "/notifications/setting", bytes.NewBuffer(payload))
	reqObj.Header.Set("Content-Type", "application/json")
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = reqObj
	httpbase.SetCurrentUserUUID(ctx, "test")
	handler.UpdateNotificationSetting(ctx)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d body %s", w.Code, w.Body.String())
	}
}

func TestUpdateNotificationSetting_ExplicitEmailDisableWithPopupMutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	nmc := mc.NewMockNotificationComponent(t)
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"timezone":                      "Asia/Shanghai",
		"is_email_notification_enabled": false,
		"popup_mutes": []map[string]any{
			{"notification_type": "system", "mute_mode": types.PopupMuteForever},
		},
	}
	nmc.EXPECT().NotificationsSetting(
		mock.MatchedBy(isOrdinaryNotificationUserContext),
		"test",
		mock.MatchedBy(func(req types.UpdateNotificationReq) bool {
			return req.TracksJSONFields() &&
				!req.UpdatesPopupPrefsOnly() &&
				req.IncludesSetting(types.SettingFieldEmailEnabled) &&
				!req.IsEmailNotificationEnabled &&
				req.PopupMutes != nil &&
				len(*req.PopupMutes) == 1 &&
				req.DoNotDisturbStartTime.IsZero() &&
				req.DoNotDisturbEndTime.IsZero()
		}),
		location,
	).Return(nil)

	handler := NewNotifierMessageHandlerWithMock(nmc)
	w := httptest.NewRecorder()
	payload, _ := json.Marshal(body)
	reqObj, _ := http.NewRequest(http.MethodPut, "/notifications/setting", bytes.NewBuffer(payload))
	reqObj.Header.Set("Content-Type", "application/json")
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = reqObj
	httpbase.SetCurrentUserUUID(ctx, "test")
	handler.UpdateNotificationSetting(ctx)
	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d body %s", w.Code, w.Body.String())
	}
}

func TestUpdateNotificationSetting_InvalidDoNotDisturbPeriod(t *testing.T) {
	gin.SetMode(gin.TestMode)
	nmc := mc.NewMockNotificationComponent(t)
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	nmc.EXPECT().NotificationsSetting(
		mock.MatchedBy(isOrdinaryNotificationUserContext),
		"test",
		mock.Anything,
		location,
	).Return(component.ErrInvalidDoNotDisturbPeriod)

	handler := NewNotifierMessageHandlerWithMock(nmc)
	w := httptest.NewRecorder()
	payload := []byte(`{"timezone":"Asia/Shanghai","is_do_not_disturb_enabled":true}`)
	reqObj, _ := http.NewRequest(http.MethodPut, "/notifications/setting", bytes.NewBuffer(payload))
	reqObj.Header.Set("Content-Type", "application/json")
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = reqObj
	httpbase.SetCurrentUserUUID(ctx, "test")
	handler.UpdateNotificationSetting(ctx)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d body %s", w.Code, w.Body.String())
	}
}

func TestUpdateNotificationSetting_EnableEmailWithoutAddressReachesComponent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	nmc := mc.NewMockNotificationComponent(t)
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	nmc.EXPECT().NotificationsSetting(
		mock.MatchedBy(isOrdinaryNotificationUserContext),
		"test",
		mock.MatchedBy(func(req types.UpdateNotificationReq) bool {
			return req.IncludesSetting(types.SettingFieldEmailEnabled) &&
				req.IsEmailNotificationEnabled &&
				req.EmailAddress == ""
		}),
		location,
	).Return(nil)

	handler := NewNotifierMessageHandlerWithMock(nmc)
	w := httptest.NewRecorder()
	payload := []byte(`{"timezone":"Asia/Shanghai","is_email_notification_enabled":true}`)
	reqObj, _ := http.NewRequest(http.MethodPut, "/notifications/setting", bytes.NewBuffer(payload))
	reqObj.Header.Set("Content-Type", "application/json")
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = reqObj
	httpbase.SetCurrentUserUUID(ctx, "test")
	handler.UpdateNotificationSetting(ctx)
	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d body %s", w.Code, w.Body.String())
	}
}

func TestUpdateNotificationSetting_MissingStoredChannelIsBadRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	nmc := mc.NewMockNotificationComponent(t)
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	nmc.EXPECT().NotificationsSetting(
		mock.MatchedBy(isOrdinaryNotificationUserContext),
		"test",
		mock.Anything,
		location,
	).Return(component.ErrPhoneNumberRequired)

	handler := NewNotifierMessageHandlerWithMock(nmc)
	w := httptest.NewRecorder()
	payload := []byte(`{"timezone":"Asia/Shanghai","is_sms_notification_enabled":true}`)
	reqObj, _ := http.NewRequest(http.MethodPut, "/notifications/setting", bytes.NewBuffer(payload))
	reqObj.Header.Set("Content-Type", "application/json")
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = reqObj
	httpbase.SetCurrentUserUUID(ctx, "test")
	handler.UpdateNotificationSetting(ctx)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d body %s", w.Code, w.Body.String())
	}
}
