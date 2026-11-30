SET statement_timeout = 0;

--bun:split

-- Engine tags are seeded by SQL migrations, not by the engine creation API.
-- The tag name must be a substring of the engine image string, otherwise
-- AddRuntimeFrameworkTag (strings.Contains) never matches it.
INSERT INTO tags (name, category, "group", scope, built_in, show_name)
VALUES ('vision', 'runtime_framework', 'inference', 'model', true, 'Vision')
ON CONFLICT (name, category, scope) DO NOTHING;

--bun:split

INSERT INTO tags (name, category, "group", scope, built_in, show_name)
VALUES ('easyocr', 'runtime_framework', 'inference', 'model', true, 'EasyOCR')
ON CONFLICT (name, category, scope) DO NOTHING;
