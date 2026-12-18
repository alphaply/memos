package ai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func openAIChatReply(content string) string {
	encoded, _ := json.Marshal(content)
	return `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":` + string(encoded) + `}}]}`
}

func TestGenerateInsights(t *testing.T) {
	var systemPrompt, userInput string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var request struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		require.Len(t, request.Messages, 2)
		systemPrompt = request.Messages[0].Content
		userInput = request.Messages[1].Content
		_, _ = io.WriteString(w, openAIChatReply("```json\n{\"overview\":\"这段时间的记录集中在运动与阅读。\",\"topics\":[{\"title\":\"运动\",\"summary\":\"坚持跑步，状态不错。\",\"related_memo_names\":[\"memos/a\",\"memos/a\",\"memos/invented\"]},{\"title\":\"阅读\",\"summary\":\"读完了一本书。\",\"related_memo_names\":[\"memos/b\"]}],\"reflection_questions\":[\"下周想尝试什么运动？\",\"最近读的书给你什么启发？\"]}\n```"))
	}))
	defer upstream.Close()

	memos := []InsightMemo{
		{Name: "memos/a", CreatedAt: "2026-12-01T10:00:00Z", Content: "今天跑步五公里，感觉很好"},
		{Name: "memos/b", CreatedAt: "2026-12-02T10:00:00Z", Content: "读完了一本书"},
	}
	report, err := GenerateInsights(t.Context(), ProviderConfig{Type: ProviderOpenAICompatible, Endpoint: upstream.URL}, "llama", memos, "关注运动")
	require.NoError(t, err)
	require.Contains(t, systemPrompt, "Chinese")
	require.JSONEq(t, `{"memos":[{"name":"memos/a","created_at":"2026-12-01T10:00:00Z","content":"今天跑步五公里，感觉很好"},{"name":"memos/b","created_at":"2026-12-02T10:00:00Z","content":"读完了一本书"}],"custom_prompt":"关注运动"}`, userInput)
	require.Equal(t, "这段时间的记录集中在运动与阅读。", report.Overview)
	require.Equal(t, []InsightTopic{
		{Title: "运动", Summary: "坚持跑步，状态不错。", RelatedMemoNames: []string{"memos/a"}},
		{Title: "阅读", Summary: "读完了一本书。", RelatedMemoNames: []string{"memos/b"}},
	}, report.Topics)
	require.Equal(t, []string{"下周想尝试什么运动？", "最近读的书给你什么启发？"}, report.ReflectionQuestions)
}

func TestGenerateInsightsEnglishPrompt(t *testing.T) {
	var systemPrompt string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var request struct {
			Messages []struct{ Role, Content string }
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		systemPrompt = request.Messages[0].Content
		_, _ = io.WriteString(w, openAIChatReply(`{"overview":"A short week.","topics":[],"reflection_questions":[]}`))
	}))
	defer upstream.Close()

	memos := []InsightMemo{{Name: "memos/a", CreatedAt: "2026-12-01", Content: "Went for a run and read a book"}}
	_, err := GenerateInsights(t.Context(), ProviderConfig{Type: ProviderOpenAICompatible, Endpoint: upstream.URL}, "llama", memos, "")
	require.NoError(t, err)
	require.Contains(t, systemPrompt, "English")
}

func TestParseInsightReportValidation(t *testing.T) {
	memos := []InsightMemo{{Name: "memos/a"}, {Name: "memos/b"}}

	_, err := parseInsightReport("not json", memos)
	require.ErrorIs(t, err, ErrUnusableResponse)

	_, err = parseInsightReport(`{"topics":[],"reflection_questions":[]}`, memos)
	require.ErrorIs(t, err, ErrUnusableResponse)

	report, err := parseInsightReport(`{
		"overview": "  Overview  ",
		"topics": [
			{"title": "", "summary": "dropped", "related_memo_names": ["memos/a"]},
			{"title": "One", "summary": "Summary", "related_memo_names": ["memos/a", "memos/b", "memos/a", "memos/unknown"]},
			{"title": "Two", "summary": "S", "related_memo_names": []},
			{"title": "Three", "summary": "S", "related_memo_names": []},
			{"title": "Four", "summary": "S", "related_memo_names": []},
			{"title": "Five", "summary": "S", "related_memo_names": []},
			{"title": "Six", "summary": "S", "related_memo_names": []}
		],
		"reflection_questions": ["  ", "Q1", "Q2", "Q3", "Q4"]
	}`, memos)
	require.NoError(t, err)
	require.Equal(t, "Overview", report.Overview)
	require.Len(t, report.Topics, 5)
	require.Equal(t, []string{"memos/a", "memos/b"}, report.Topics[0].RelatedMemoNames)
	require.Equal(t, []string{"Q1", "Q2", "Q3"}, report.ReflectionQuestions)
}

func TestAskMemos(t *testing.T) {
	var systemPrompt, userInput string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var request struct {
			Messages []struct{ Role, Content string }
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		require.Len(t, request.Messages, 2)
		systemPrompt = request.Messages[0].Content
		userInput = request.Messages[1].Content
		_, _ = io.WriteString(w, openAIChatReply("{\"answer\":\"你最近在坚持跑步 [memos/a]。\",\"referenced_memo_names\":[\"memos/a\",\"memos/invented\",\"memos/a\"]}"))
	}))
	defer upstream.Close()

	memos := []InsightMemo{{Name: "memos/a", CreatedAt: "2026-12-01T10:00:00Z", Content: "今天跑步五公里"}}
	result, err := AskMemos(t.Context(), ProviderConfig{Type: ProviderOpenAICompatible, Endpoint: upstream.URL}, "llama", "我最近在坚持什么？", memos)
	require.NoError(t, err)
	require.Contains(t, systemPrompt, "Chinese")
	require.JSONEq(t, `{"question":"我最近在坚持什么？","memos":[{"name":"memos/a","created_at":"2026-12-01T10:00:00Z","content":"今天跑步五公里"}]}`, userInput)
	require.Equal(t, "你最近在坚持跑步 [memos/a]。", result.Answer)
	require.Equal(t, []string{"memos/a"}, result.ReferencedMemoNames)
}

func TestAskMemosReplyValidation(t *testing.T) {
	memos := []InsightMemo{{Name: "memos/a"}}
	_, err := parseAskMemosResult("not json", memos)
	require.ErrorIs(t, err, ErrUnusableResponse)

	_, err = parseAskMemosResult(`{"answer":"   "}`, memos)
	require.ErrorIs(t, err, ErrUnusableResponse)

	result, err := parseAskMemosResult("```json\n{\"answer\":\"Done.\",\"referenced_memo_names\":[\"memos/unknown\"]}\n```", memos)
	require.NoError(t, err)
	require.Equal(t, "Done.", result.Answer)
	require.Empty(t, result.ReferencedMemoNames)
}

func TestDominantLanguage(t *testing.T) {
	require.Equal(t, "Chinese", dominantLanguage("今天 #跑步 5公里"))
	require.Equal(t, "English", dominantLanguage("Ran 5km today #running"))
	require.Equal(t, "Chinese", dominantLanguage("今天跑步", "Focus on running"))
}
