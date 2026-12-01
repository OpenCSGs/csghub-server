SET statement_timeout = 0;

--bun:split

-- Only fill metadata for rows that are not referenced by any repository yet.
-- Referenced rows keep their current display name, group and i18n key so that
-- existing model pages do not change.
UPDATE tags
SET "group" = COALESCE(NULLIF("group", ''), 'computer_vision'),
    show_name = COALESCE(NULLIF(show_name, ''), '零样本目标检测'),
    i18n_key = COALESCE(NULLIF(i18n_key, ''), 'zero-shot-object-detection'),
    updated_at = CURRENT_TIMESTAMP
WHERE name = 'zero-shot-object-detection'
  AND scope = 'model'
  AND category = 'task'
  AND NOT EXISTS (
    SELECT 1
    FROM repository_tags rt
    WHERE rt.tag_id = tags.id
  );

--bun:split

UPDATE tags
SET "group" = COALESCE(NULLIF("group", ''), 'computer_vision'),
    show_name = COALESCE(NULLIF(show_name, ''), '通用掩码生成'),
    i18n_key = COALESCE(NULLIF(i18n_key, ''), 'mask-generation'),
    updated_at = CURRENT_TIMESTAMP
WHERE name = 'mask-generation'
  AND scope = 'model'
  AND category = 'task'
  AND NOT EXISTS (
    SELECT 1
    FROM repository_tags rt
    WHERE rt.tag_id = tags.id
  );

--bun:split

INSERT INTO tags (name, category, "group", scope, show_name, i18n_key, built_in)
SELECT
    'zero-shot-object-detection',
    'task',
    'computer_vision',
    'model',
    '零样本目标检测',
    'zero-shot-object-detection',
    true
WHERE NOT EXISTS (
    SELECT 1
    FROM tags
    WHERE name = 'zero-shot-object-detection'
      AND scope = 'model'
      AND category = 'task'
);

--bun:split

INSERT INTO tags (name, category, "group", scope, show_name, i18n_key, built_in)
SELECT
    'mask-generation',
    'task',
    'computer_vision',
    'model',
    '通用掩码生成',
    'mask-generation',
    true
WHERE NOT EXISTS (
    SELECT 1
    FROM tags
    WHERE name = 'mask-generation'
      AND scope = 'model'
      AND category = 'task'
);
