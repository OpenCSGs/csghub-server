SET statement_timeout = 0;

--bun:split

ALTER TABLE notification_settings DROP COLUMN IF EXISTS popup_mutes;

--bun:split

ALTER TABLE notification_settings DROP COLUMN IF EXISTS reminder_style;
