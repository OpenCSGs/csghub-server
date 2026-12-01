package i18n

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestTranslateTextTagKeyCaseInsensitive covers tag display names whose stored
// i18n key differs from the locale file only by letter case.
func TestTranslateTextTagKeyCaseInsensitive(t *testing.T) {
	InitLocalizersFromEmbedFile()

	cases := []struct {
		lang      string
		messageID string
		want      string
	}{
		{"zh-CN", "Tag.I18nKey.automotive", "汽车"},
		{"zh-HK", "Tag.I18nKey.automotive", "汽車"},
		{"en-US", "Tag.I18nKey.automotive", "automotive"},
		{"zh-CN", "Tag.I18nKey.manufacturing", "制造业"},
		// Exact matches must keep their existing behaviour.
		{"zh-CN", "Tag.I18nKey.Automotive", "汽车"},
	}
	for _, c := range cases {
		t.Run(c.lang+"/"+c.messageID, func(t *testing.T) {
			got, ok := TranslateText(c.lang, c.messageID, c.messageID)
			require.True(t, ok, "translation missing for %s", c.messageID)
			require.Equal(t, c.want, got)
		})
	}
}

// TestTranslateTextWithDataTagKeyCaseInsensitive verifies the templated entry
// point applies the same fallback.
func TestTranslateTextWithDataTagKeyCaseInsensitive(t *testing.T) {
	InitLocalizersFromEmbedFile()

	got := TranslateTextWithData("zh-CN", "Tag.I18nKey.automotive", nil)
	require.Equal(t, "汽车", got)
}

// TestTranslateTextUnknownTagKey ensures the fallback never invents a
// translation for a key that is absent from the locale files.
func TestTranslateTextUnknownTagKey(t *testing.T) {
	InitLocalizersFromEmbedFile()

	got, ok := TranslateText("zh-CN", "Tag.I18nKey.no-such-tag", "fallback")
	require.False(t, ok)
	require.Equal(t, "fallback", got)
}

// TestTranslateTextNonTagKeysStayCaseSensitive ensures the fallback is scoped to
// tag display names and other message namespaces keep exact matching.
func TestTranslateTextNonTagKeysStayCaseSensitive(t *testing.T) {
	InitLocalizersFromEmbedFile()

	_, ok := TranslateText("zh-CN", "error.user-err-31", "fallback")
	require.False(t, ok, "non-tag message IDs must not be resolved case-insensitively")

	got, ok := TranslateText("zh-CN", "error.USER-ERR-31", "fallback")
	require.True(t, ok)
	require.NotEqual(t, "fallback", got)
}

// TestTagKeyIndexIntegrity checks every indexed entry maps a lowercase key to a
// single canonical message ID.
func TestTagKeyIndexIntegrity(t *testing.T) {
	InitLocalizersFromEmbedFile()

	require.NotEmpty(t, tagKeyIndex)
	for lang, index := range tagKeyIndex {
		require.NotEmpty(t, index, "empty tag key index for %s", lang)
		seen := make(map[string]bool, len(index))
		for lower, canonical := range index {
			require.Equal(t, strings.ToLower(canonical), lower, "index key is not lowercase")
			require.True(t, strings.HasPrefix(canonical, tagI18nKeyPrefix), "unexpected namespace: %s", canonical)
			require.False(t, seen[canonical], "duplicate canonical message ID: %s", canonical)
			seen[canonical] = true
		}
	}
}

// TestTranslateInterfaceTagShowName covers the response path that renders tag
// display names: a lowercase stored key still resolves through the i18n tag.
func TestTranslateInterfaceTagShowName(t *testing.T) {
	InitLocalizersFromEmbedFile()

	type repoTag struct {
		ShowName string `json:"show_name" i18n:"Tag.I18nKey"`
	}

	translated := TranslateInterface(repoTag{ShowName: "automotive"}, "zh-CN")
	got, ok := translated.(repoTag)
	require.True(t, ok)
	require.Equal(t, "汽车", got.ShowName)

	// Unknown keys keep falling back to the stored value.
	translated = TranslateInterface(repoTag{ShowName: "no-such-tag"}, "zh-CN")
	got, ok = translated.(repoTag)
	require.True(t, ok)
	require.Equal(t, "no-such-tag", got.ShowName)
}
