package ai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSuggestTagStyles(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{\"choices\":[{\"finish_reason\":\"stop\",\"message\":{\"role\":\"assistant\",\"content\":\"```json\\n{\\\"styles\\\":[{\\\"tag\\\":\\\"#work\\\",\\\"color\\\":\\\"#ABC\\\",\\\"emoji\\\":\\\" 💼 \\\"},{\\\"tag\\\":\\\"unknown\\\",\\\"color\\\":\\\"#112233\\\",\\\"emoji\\\":\\\"❓\\\"},{\\\"tag\\\":\\\"work\\\",\\\"color\\\":\\\"#000000\\\",\\\"emoji\\\":\\\"🔁\\\"},{\\\"tag\\\":\\\"study\\\",\\\"color\\\":\\\"nope\\\",\\\"emoji\\\":\\\"📚\\\"},{\\\"tag\\\":\\\"travel\\\",\\\"color\\\":\\\"448bed\\\",\\\"emoji\\\":\\\"✈️\\\"}]}\\n```\"}}]}")
	}))
	defer upstream.Close()

	styles, err := SuggestTagStyles(t.Context(), ProviderConfig{Type: ProviderOpenAICompatible, Endpoint: upstream.URL}, "llama", []string{"work", "study", "travel"})
	require.NoError(t, err)
	require.Equal(t, []TagStyleSuggestion{
		{Tag: "work", Color: "#aabbcc", Emoji: "💼"},
		{Tag: "travel", Color: "#448bed", Emoji: "✈️"},
	}, styles)
}

func TestSuggestTagStylesEmptyInput(t *testing.T) {
	styles, err := SuggestTagStyles(t.Context(), ProviderConfig{}, "model", nil)
	require.NoError(t, err)
	require.Empty(t, styles)
}

func TestParseTagStyleSuggestionsRejectsInvalidReply(t *testing.T) {
	_, err := parseTagStyleSuggestions("not json", []string{"work"})
	require.ErrorIs(t, err, ErrUnusableResponse)

	styles, err := parseTagStyleSuggestions("```json\n{\"styles\":[{\"tag\":\"work\",\"color\":\"#448bed\",\"emoji\":\"📚\"}]}\n```", []string{"work"})
	require.NoError(t, err)
	require.Equal(t, []TagStyleSuggestion{{Tag: "work", Color: "#448bed", Emoji: "📚"}}, styles)
}
