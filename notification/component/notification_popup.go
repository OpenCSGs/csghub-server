package component

import (
	"errors"
	"time"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

// ErrInvalidDoNotDisturbPeriod is returned when a request leaves do-not-disturb
// enabled without two set boundaries that PollNewNotifications can match.
// An omitted boundary is the Go zero time. An explicit 00:00 is a set clock
// time and stays valid. Equal clock boundaries never suppress notifications.
var ErrInvalidDoNotDisturbPeriod = errors.New("do not disturb start and end must both be set and different")

// ErrEmailAddressRequired is returned when email notifications are turned on
// and the merged setting still has no address. A partial update can omit the
// address when one is already stored.
var ErrEmailAddressRequired = errors.New("email address is empty")

// ErrPhoneNumberRequired is returned when SMS notifications are turned on
// and the merged setting still has no phone number.
var ErrPhoneNumberRequired = errors.New("phone number is empty")

func ensurePopupPrefDefaults(setting *database.NotificationSetting) {
	if setting.ReminderStyle == "" {
		setting.ReminderStyle = types.ReminderStyleTemporary
	}
	if setting.PopupMutes == nil {
		setting.PopupMutes = []database.NotificationPopupMute{}
	}
}

func applyNotificationUpdate(setting *database.NotificationSetting, req types.UpdateNotificationReq) error {
	if req.UpdatesPopupPrefsOnly() {
		applyPopupPrefs(setting, req)
		return nil
	}
	if req.TracksJSONFields() {
		return applyPresentNotificationFields(setting, req)
	}
	return applyFullNotificationSetting(setting, req)
}

func applyPresentNotificationFields(setting *database.NotificationSetting, req types.UpdateNotificationReq) error {
	if req.IncludesSetting(types.SettingFieldSubNotificationType) {
		setting.SubNotificationType = req.SubNotificationType
	}
	if req.IncludesSetting(types.SettingFieldEmailAddress) && req.EmailAddress != "" {
		setting.EmailAddress = req.EmailAddress
	}
	if req.IncludesSetting(types.SettingFieldEmailEnabled) {
		if req.IsEmailNotificationEnabled && setting.EmailAddress == "" {
			return ErrEmailAddressRequired
		}
		setting.IsEmailNotificationEnabled = req.IsEmailNotificationEnabled
	}
	if req.IncludesSetting(types.SettingFieldPhoneNumber) && req.PhoneNumber != "" {
		setting.PhoneNumber = req.PhoneNumber
	}
	if req.IncludesSetting(types.SettingFieldSMSEnabled) {
		if req.IsSMSNotificationEnabled && setting.PhoneNumber == "" {
			return ErrPhoneNumberRequired
		}
		setting.IsSMSNotificationEnabled = req.IsSMSNotificationEnabled
	}
	if req.IncludesSetting(types.SettingFieldDoNotDisturbEnabled) {
		setting.IsDoNotDisturbEnabled = req.IsDoNotDisturbEnabled
	}
	if req.IncludesSetting(types.SettingFieldDoNotDisturbStart) {
		setting.DoNotDisturbStartTime = req.DoNotDisturbStartTime
	}
	if req.IncludesSetting(types.SettingFieldDoNotDisturbEnd) {
		setting.DoNotDisturbEndTime = req.DoNotDisturbEndTime
	}
	if req.IncludesSetting(types.SettingFieldMessageTTL) && req.MessageTTL > 0 {
		setting.MessageTTL = time.Duration(req.MessageTTL)
	}
	applyPopupPrefs(setting, req)
	return nil
}

func applyFullNotificationSetting(setting *database.NotificationSetting, req types.UpdateNotificationReq) error {
	setting.SubNotificationType = req.SubNotificationType
	if req.IsEmailNotificationEnabled && req.EmailAddress == "" {
		return ErrEmailAddressRequired
	}
	if req.EmailAddress != "" {
		setting.EmailAddress = req.EmailAddress
	}
	setting.IsEmailNotificationEnabled = req.IsEmailNotificationEnabled
	if req.IsSMSNotificationEnabled && req.PhoneNumber == "" {
		return ErrPhoneNumberRequired
	}
	if req.PhoneNumber != "" {
		setting.PhoneNumber = req.PhoneNumber
	}
	setting.IsSMSNotificationEnabled = req.IsSMSNotificationEnabled
	setting.IsDoNotDisturbEnabled = req.IsDoNotDisturbEnabled
	setting.DoNotDisturbStartTime = req.DoNotDisturbStartTime
	setting.DoNotDisturbEndTime = req.DoNotDisturbEndTime
	if req.MessageTTL > 0 {
		setting.MessageTTL = time.Duration(req.MessageTTL)
	}
	applyPopupPrefs(setting, req)
	return nil
}

// validateMergedDoNotDisturb runs after the setting fields are merged inside
// the row transaction. Enabling do-not-disturb, or rewriting its bounds while
// it stays enabled, requires both boundaries to be set and to differ by clock
// time. A partial update that does not touch those fields keeps a previously
// stored window, including a legacy invalid one.
func validateMergedDoNotDisturb(setting *database.NotificationSetting, req types.UpdateNotificationReq) error {
	if setting == nil || !setting.IsDoNotDisturbEnabled || !reqTouchesDoNotDisturb(req) {
		return nil
	}
	if !doNotDisturbTimeSet(setting.DoNotDisturbStartTime) || !doNotDisturbTimeSet(setting.DoNotDisturbEndTime) {
		return ErrInvalidDoNotDisturbPeriod
	}
	if sameDoNotDisturbBoundary(setting.DoNotDisturbStartTime, setting.DoNotDisturbEndTime) {
		return ErrInvalidDoNotDisturbPeriod
	}
	return nil
}

// doNotDisturbTimeSet reports a clock time written by the handler or loaded
// from storage. The Go zero means that boundary was never set. An explicit
// 00:00 uses a non-zero date, so it remains a valid boundary.
func doNotDisturbTimeSet(value time.Time) bool {
	return !value.IsZero()
}

func reqTouchesDoNotDisturb(req types.UpdateNotificationReq) bool {
	if !req.TracksJSONFields() {
		return true
	}
	return req.IncludesSetting(types.SettingFieldDoNotDisturbEnabled) ||
		req.IncludesSetting(types.SettingFieldDoNotDisturbStart) ||
		req.IncludesSetting(types.SettingFieldDoNotDisturbEnd)
}

func sameDoNotDisturbBoundary(start, end time.Time) bool {
	return start.Hour() == end.Hour() && start.Minute() == end.Minute()
}

func applyPopupPrefs(setting *database.NotificationSetting, req types.UpdateNotificationReq) {
	if req.ReminderStyle != nil {
		setting.ReminderStyle = *req.ReminderStyle
	}
	if req.PopupMutes != nil {
		setting.PopupMutes = mergePopupMutes(setting.PopupMutes, *req.PopupMutes)
	}
}

func mergePopupMutes(existing []database.NotificationPopupMute, incoming []types.PopupMute) []database.NotificationPopupMute {
	merged := make([]database.NotificationPopupMute, 0, len(existing)+len(incoming))
	index := make(map[string]int, len(existing)+len(incoming))
	for _, item := range existing {
		if item.NotificationType == "" {
			continue
		}
		if _, ok := index[item.NotificationType]; ok {
			continue
		}
		index[item.NotificationType] = len(merged)
		merged = append(merged, item)
	}
	for _, item := range incoming {
		stored := database.NotificationPopupMute{
			NotificationType: item.NotificationType,
			MuteMode:         item.MuteMode,
			MuteUntil:        item.MuteUntil,
		}
		if item.MuteMode == types.PopupMuteForever {
			stored.MuteUntil = nil
		}
		if pos, ok := index[item.NotificationType]; ok {
			merged[pos] = stored
			continue
		}
		index[item.NotificationType] = len(merged)
		merged = append(merged, stored)
	}
	return merged
}

func normalizeReminderStyle(style string) string {
	if style == types.ReminderStylePersistent {
		return types.ReminderStylePersistent
	}
	return types.ReminderStyleTemporary
}

func visiblePopupMutes(mutes []database.NotificationPopupMute, now time.Time, location *time.Location) []types.PopupMute {
	visible := make([]types.PopupMute, 0)
	for _, mute := range mutes {
		if !popupMuteActive(mute, now, location) {
			continue
		}
		item := types.PopupMute{
			NotificationType: mute.NotificationType,
			MuteMode:         mute.MuteMode,
			MuteUntil:        mute.MuteUntil,
		}
		if mute.MuteMode == types.PopupMuteForever {
			item.MuteUntil = nil
		}
		visible = append(visible, item)
	}
	return visible
}

func activePopupMuteTypes(mutes []database.NotificationPopupMute, now time.Time, location *time.Location) []string {
	if len(mutes) == 0 {
		return nil
	}
	excluded := make([]string, 0, len(mutes))
	for _, mute := range mutes {
		if popupMuteActive(mute, now, location) {
			excluded = append(excluded, mute.NotificationType)
		}
	}
	if len(excluded) == 0 {
		return nil
	}
	return excluded
}

func withoutMutedMessages(setting *database.NotificationSetting, messages []database.NotificationUserMessageView, now time.Time, location *time.Location) []database.NotificationUserMessageView {
	if setting == nil || len(setting.PopupMutes) == 0 {
		return messages
	}
	kept := make([]database.NotificationUserMessageView, 0, len(messages))
	for _, msg := range messages {
		if popupTypeMuted(setting.PopupMutes, msg.NotificationType, now, location) {
			continue
		}
		kept = append(kept, msg)
	}
	return kept
}

func popupTypeMuted(mutes []database.NotificationPopupMute, notificationType string, now time.Time, location *time.Location) bool {
	if notificationType == "" {
		return false
	}
	for _, mute := range mutes {
		if mute.NotificationType == notificationType && popupMuteActive(mute, now, location) {
			return true
		}
	}
	return false
}

func popupMuteActive(mute database.NotificationPopupMute, now time.Time, location *time.Location) bool {
	switch mute.MuteMode {
	case types.PopupMuteForever:
		return mute.NotificationType != ""
	case types.PopupMuteToday:
		if mute.NotificationType == "" {
			return false
		}
		if mute.MuteUntil != nil && !mute.MuteUntil.IsZero() {
			return now.Before(*mute.MuteUntil)
		}
		if location == nil {
			location = time.UTC
		}
		return now.Before(endOfLocalDay(now, location))
	default:
		return false
	}
}

func endOfLocalDay(now time.Time, location *time.Location) time.Time {
	local := now.In(location)
	return time.Date(local.Year(), local.Month(), local.Day(), 23, 59, 59, int(time.Millisecond*999), location)
}
