package api

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/usememos/memos/internal/ratelimit"
	apipb "github.com/usememos/memos/proto/gen/api"
	"github.com/usememos/memos/provider/ai"
	"github.com/usememos/memos/store"
)

const (
	maxInsightsMemoCount      = 60
	maxAskMemosCount          = 40
	maxAskMemosCandidates     = 1000
	maxInsightsPromptBytes    = 24 * 1024
	maxInsightsCustomPrompt   = 500
	maxAskMemosQuestionLength = 2000
	maxInsightsTagLength      = 256
)

// GenerateInsights creates an insights report from the caller's memos.
func (s *APIService) GenerateInsights(ctx context.Context, req *apipb.GenerateInsightsRequest) (*apipb.GenerateInsightsResponse, error) {
	user, err := s.fetchCurrentUser(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to get current user")
	}
	if user == nil {
		return nil, status.Errorf(codes.Unauthenticated, "user not authenticated")
	}
	timeRange, ok := normalizeInsightsTimeRange(req.GetTimeRange(), "month")
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "time_range must be week, month, quarter, or all")
	}
	tag, ok := normalizeInsightsTag(req.GetTag())
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "tag must be at most %d characters", maxInsightsTagLength)
	}
	customPrompt := strings.TrimSpace(req.GetCustomPrompt())
	if utf8.RuneCountInString(customPrompt) > maxInsightsCustomPrompt {
		return nil, status.Errorf(codes.InvalidArgument, "custom_prompt must be at most %d characters", maxInsightsCustomPrompt)
	}
	setting, err := s.Store.GetInstanceAISetting(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to get AI settings")
	}
	cfg := setting.GetTextGeneration()
	if cfg.GetProviderId() == "" || cfg.GetModel() == "" {
		return nil, status.Errorf(codes.FailedPrecondition, "text generation is not configured")
	}
	provider, err := s.resolveAIProvider(setting, cfg.ProviderId)
	if err != nil {
		return nil, err
	}
	memos, err := s.listInsightsMemos(ctx, user.ID, timeRange, tag, maxInsightsMemoCount)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to list memos")
	}
	insightMemos := buildInsightMemos(memos, maxInsightsMemoCount, maxInsightsPromptBytes)
	if len(insightMemos) == 0 {
		return nil, status.Errorf(codes.FailedPrecondition, "no memos found for the selected filters")
	}
	// Charged last, so only a request that reaches the provider spends the budget.
	if err := s.throttleAndCharge(ratelimit.ScopeSuggestTagsUser, userKey(user.ID), 1); err != nil {
		return nil, err
	}
	report, err := ai.GenerateInsights(ctx, provider, cfg.Model, insightMemos, customPrompt)
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		failure := ai.ClassifyFailure(err)
		logAIFailure("generate_insights", provider, cfg.Model, failure)
		return nil, newAIFailureError("failed to generate insights: ", provider, failure)
	}
	topics := make([]*apipb.InsightTopic, 0, len(report.Topics))
	for _, topic := range report.Topics {
		topics = append(topics, &apipb.InsightTopic{
			Title:            topic.Title,
			Summary:          topic.Summary,
			RelatedMemoNames: topic.RelatedMemoNames,
		})
	}
	return &apipb.GenerateInsightsResponse{
		Overview:            report.Overview,
		Topics:              topics,
		ReflectionQuestions: report.ReflectionQuestions,
		AnalyzedMemoCount:   int32(len(insightMemos)),
	}, nil
}

// AskMemos answers a question from the caller's memos.
func (s *APIService) AskMemos(ctx context.Context, req *apipb.AskMemosRequest) (*apipb.AskMemosResponse, error) {
	user, err := s.fetchCurrentUser(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to get current user")
	}
	if user == nil {
		return nil, status.Errorf(codes.Unauthenticated, "user not authenticated")
	}
	question := strings.TrimSpace(req.GetQuestion())
	if question == "" || utf8.RuneCountInString(question) > maxAskMemosQuestionLength {
		return nil, status.Errorf(codes.InvalidArgument, "provide a nonempty question of at most %d characters", maxAskMemosQuestionLength)
	}
	timeRange, ok := normalizeInsightsTimeRange(req.GetTimeRange(), "all")
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "time_range must be week, month, quarter, or all")
	}
	tag, ok := normalizeInsightsTag(req.GetTag())
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "tag must be at most %d characters", maxInsightsTagLength)
	}
	setting, err := s.Store.GetInstanceAISetting(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to get AI settings")
	}
	cfg := setting.GetTextGeneration()
	if cfg.GetProviderId() == "" || cfg.GetModel() == "" {
		return nil, status.Errorf(codes.FailedPrecondition, "text generation is not configured")
	}
	provider, err := s.resolveAIProvider(setting, cfg.ProviderId)
	if err != nil {
		return nil, err
	}
	memos, err := s.listInsightsMemos(ctx, user.ID, timeRange, tag, maxAskMemosCandidates)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to list memos")
	}
	ranked := rankAskMemos(question, memos)
	askMemos := buildInsightMemos(ranked, maxAskMemosCount, maxInsightsPromptBytes)
	if len(askMemos) == 0 {
		return nil, status.Errorf(codes.FailedPrecondition, "no memos found for the selected filters")
	}
	// Charged last, so only a request that reaches the provider spends the budget.
	if err := s.throttleAndCharge(ratelimit.ScopeSuggestTagsUser, userKey(user.ID), 1); err != nil {
		return nil, err
	}
	result, err := ai.AskMemos(ctx, provider, cfg.Model, question, askMemos)
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		failure := ai.ClassifyFailure(err)
		logAIFailure("ask_memos", provider, cfg.Model, failure)
		return nil, newAIFailureError("failed to ask memos: ", provider, failure)
	}
	return &apipb.AskMemosResponse{
		Answer:              result.Answer,
		ReferencedMemoNames: result.ReferencedMemoNames,
	}, nil
}

func (s *APIService) listInsightsMemos(ctx context.Context, userID int32, timeRange, tag string, limit int) ([]*store.Memo, error) {
	normal := store.Normal
	find := &store.FindMemo{
		CreatorID:      &userID,
		RowStatus:      &normal,
		OrderByTimeAsc: false,
		Limit:          &limit,
	}
	conditions := make([]string, 0, 2)
	if tag != "" {
		encoded, err := json.Marshal(tag)
		if err != nil {
			return nil, err
		}
		conditions = append(conditions, fmt.Sprintf("tag in [%s]", encoded))
	}
	if cutoff := insightsTimeCutoff(timeRange, time.Now()); !cutoff.IsZero() {
		conditions = append(conditions, fmt.Sprintf("created_ts >= timestamp(%d)", cutoff.Unix()))
	}
	if len(conditions) > 0 {
		find.Filters = []string{strings.Join(conditions, " && ")}
	}
	return s.Store.ListMemos(ctx, find)
}

func normalizeInsightsTimeRange(value, fallback string) (string, bool) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return fallback, true
	}
	switch value {
	case "week", "month", "quarter", "all":
		return value, true
	default:
		return "", false
	}
}

func normalizeInsightsTag(value string) (string, bool) {
	tag := strings.TrimPrefix(strings.TrimSpace(value), "#")
	tag = strings.TrimSpace(tag)
	if len(tag) > maxInsightsTagLength {
		return "", false
	}
	return tag, true
}

func insightsTimeCutoff(timeRange string, now time.Time) time.Time {
	switch timeRange {
	case "week":
		return now.AddDate(0, 0, -7)
	case "month":
		return now.AddDate(0, -1, 0)
	case "quarter":
		return now.AddDate(0, -3, 0)
	default:
		return time.Time{}
	}
}

func buildInsightMemos(memos []*store.Memo, maxMemos, maxBytes int) []ai.InsightMemo {
	result := make([]ai.InsightMemo, 0, min(len(memos), maxMemos))
	totalBytes := 0
	for _, memo := range memos {
		if memo == nil || len(result) >= maxMemos {
			break
		}
		content := strings.TrimSpace(memo.Content)
		if content == "" {
			continue
		}
		remaining := maxBytes - totalBytes
		if remaining <= 0 {
			break
		}
		if len(content) > remaining {
			content = truncateInsightText(content, remaining)
		}
		if content == "" {
			continue
		}
		result = append(result, ai.InsightMemo{
			Name:      buildMemoName(memo.UID),
			CreatedAt: time.Unix(memo.CreatedTs, 0).UTC().Format(time.RFC3339),
			Content:   content,
		})
		totalBytes += len(content)
	}
	return result
}

// truncateInsightText cuts text to at most maxBytes without splitting a UTF-8
// rune.
func truncateInsightText(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	if maxBytes <= 0 {
		return ""
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut])
}

func rankAskMemos(question string, memos []*store.Memo) []*store.Memo {
	keywords := questionKeywords(question)
	if len(keywords) == 0 {
		return memos
	}
	type scoredMemo struct {
		memo  *store.Memo
		score int
		index int
	}
	scored := make([]scoredMemo, 0, len(memos))
	for index, memo := range memos {
		if memo == nil {
			continue
		}
		content := strings.ToLower(memo.Content)
		score := 0
		for _, keyword := range keywords {
			if strings.Contains(content, keyword) {
				score++
			}
		}
		if memo.Payload != nil {
			for _, tag := range memo.Payload.GetTags() {
				lowerTag := strings.ToLower(tag)
				for _, keyword := range keywords {
					if lowerTag == keyword {
						score++
					}
				}
			}
		}
		scored = append(scored, scoredMemo{memo: memo, score: score, index: index})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].index < scored[j].index
	})
	ranked := make([]*store.Memo, 0, len(scored))
	for _, item := range scored {
		ranked = append(ranked, item.memo)
	}
	return ranked
}

var questionStopWords = map[string]bool{
	// English function words.
	"a": true, "about": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true,
	"did": true, "do": true, "does": true, "for": true, "from": true, "had": true, "has": true, "have": true,
	"how": true, "i": true, "in": true, "is": true, "it": true, "me": true, "my": true, "of": true,
	"on": true, "or": true, "that": true, "the": true, "this": true, "to": true, "was": true, "were": true,
	"what": true, "when": true, "where": true, "which": true, "who": true, "why": true, "with": true,
	// Common Chinese particles.
	"的": true, "了": true, "在": true, "是": true, "我": true, "有": true, "和": true, "与": true,
	"及": true, "或": true, "你": true, "他": true, "她": true, "它": true, "们": true, "这": true,
	"那": true, "什": true, "么": true, "吗": true, "呢": true, "吧": true, "啊": true, "怎": true,
}

func questionKeywords(question string) []string {
	keywords := make([]string, 0, 16)
	seen := make(map[string]bool, 16)
	add := func(keyword string) {
		if keyword == "" || seen[keyword] {
			return
		}
		seen[keyword] = true
		keywords = append(keywords, keyword)
	}
	var word strings.Builder
	flushWord := func() {
		if word.Len() >= 2 {
			lower := word.String()
			if !questionStopWords[lower] {
				add(lower)
			}
		}
		word.Reset()
	}
	hanRun := make([]rune, 0, 8)
	flushHan := func() {
		for i, r := range hanRun {
			if questionStopWords[string(r)] {
				continue
			}
			add(string(r))
			if i+1 < len(hanRun) {
				add(string(hanRun[i : i+2]))
			}
		}
		hanRun = hanRun[:0]
	}
	for _, r := range strings.ToLower(question) {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			hanRun = append(hanRun, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushHan()
			word.WriteRune(r)
		default:
			flushWord()
			flushHan()
		}
	}
	flushWord()
	flushHan()
	return keywords
}
