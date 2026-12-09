SET statement_timeout = 0;

--bun:split

ALTER TABLE notification_settings ADD COLUMN IF NOT EXISTS reminder_style VARCHAR NOT NULL DEFAULT 'temporary';

--bun:split

ALTER TABLE notification_settings ADD COLUMN IF NOT EXISTS popup_mutes JSONB NOT NULL DEFAULT '[]'::jsonb;
